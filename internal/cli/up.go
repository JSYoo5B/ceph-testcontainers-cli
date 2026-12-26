package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/fixture"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

func (a *app) up() *cobra.Command {
	var (
		file    string
		spec    fixture.Spec
		timeout time.Duration
	)
	command := &cobra.Command{
		Use:   "up NAME",
		Short: "Start a cluster and wait until it is ready",
		Long: `Start a cluster and wait until clients can do I/O.

The cluster file is a Cluster document of ceph-testcontainers-go. Its images
come from the document or from --image. Without a file, the cluster has one
monitor, one manager and two OSDs.

Interrupting this command does not stop the cluster. Use down for that.`,
		Example: `  ceph-testcontainers up dev
  ceph-testcontainers up dev -f cluster.yaml --image quay.io/ceph/ceph:v20.2.6`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := a.dir.CheckName(name); err != nil {
				return err
			}
			if timeout <= 0 {
				return errors.New("--timeout must be positive")
			}
			if file != "" {
				var err error
				if spec.Document, err = readFile(cmd.InOrStdin(), file); err != nil {
					return err
				}
				if len(spec.Document) == 0 {
					return fmt.Errorf("cluster file %s is empty", file)
				}
			} else if spec.Image == "" {
				spec.Image = fixture.DefaultImage
			}
			if _, err := spec.Options(); err != nil {
				return err
			}
			id, err := a.launch(name, launchSpec{Cluster: spec, Timeout: timeout})
			if err != nil {
				return err
			}
			fmt.Fprintf(a.err, "Starting cluster %s\n", name)
			cluster, err := a.waitReady(cmd.Context(), name, id)
			if err != nil {
				return err
			}
			return a.printCluster(cluster)
		},
	}
	flags := command.Flags()
	flags.StringVarP(&file, "file", "f", "", "cluster file in YAML or JSON, or - for standard input")
	flags.StringVar(&spec.Image, "image", "", "Ceph image for every role (default "+fixture.DefaultImage+" without --file)")
	flags.BoolVar(&spec.HostNetwork, "host-network", false, "run on the Docker host's network, so that processes on that host can connect")
	flags.DurationVar(&timeout, "timeout", 15*time.Minute, "limit for the start, including image pulls")
	return command
}

func readFile(stdin io.Reader, path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(path)
}

// launchSpec travels to the controller through its standard input, because a
// cluster file can contain secrets.
type launchSpec struct {
	Record  state.Record
	Cluster fixture.Spec
	Timeout time.Duration
	// ParentPID lets the controller notice that this command is gone.
	ParentPID int
}

// launch claims the name and hands the claim to a new controller process.
func (a *app) launch(name string, spec launchSpec) (id string, err error) {
	claim, err := a.dir.Claim(name)
	if errors.Is(err, state.ErrLocked) {
		return "", fmt.Errorf("cluster %s already exists", name)
	}
	if err != nil {
		return "", err
	}
	defer claim.Close() // The controller has its own copy.
	switch old, err := a.dir.Load(name); {
	case errors.Is(err, state.ErrNotFound):
	case err != nil:
		return "", err
	case old.Phase == state.Failed: // Its resources are gone.
	default:
		return "", fmt.Errorf("the controller of an earlier cluster %s died; run down %s first", name, name)
	}
	if err := a.dir.Remove(name); err != nil {
		return "", err
	}
	spec.Record = state.Record{Name: name, ID: rand.Text(), Phase: state.Starting, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	spec.ParentPID = os.Getpid()
	if err := a.dir.Save(spec.Record); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, a.dir.Remove(name))
		}
	}()

	input, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	output, err := os.OpenFile(a.dir.Log(name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", err
	}
	defer output.Close()
	process := exec.Command(executable, controllerCommand)
	process.Dir = "/"
	process.Stdout, process.Stderr = output, output
	process.ExtraFiles = []*os.File{claim}
	// A new session keeps terminal signals and hangups away.
	process.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := process.StdinPipe()
	if err != nil {
		return "", err
	}
	if err := process.Start(); err != nil {
		return "", err
	}
	_, writeErr := stdin.Write(input)
	if err := errors.Join(writeErr, stdin.Close()); err != nil {
		// Without its input the controller starts nothing.
		_ = process.Process.Kill()
		_ = process.Wait()
		return "", fmt.Errorf("start controller: %w", err)
	}
	go func() { _ = process.Wait() }()
	return spec.Record.ID, nil
}

// waitReady needs no limit of its own: the controller bounds the start.
func (a *app) waitReady(ctx context.Context, name, id string) (control.Cluster, error) {
	for {
		cluster, _, err := a.find(ctx, name, false)
		switch {
		case ctx.Err() != nil:
			return control.Cluster{}, fmt.Errorf("interrupted; cluster %s is still starting, use status or down", name)
		case err != nil && !errors.Is(err, state.ErrNotFound):
			return control.Cluster{}, err
		case err != nil || cluster.ID != id:
			return control.Cluster{}, fmt.Errorf("cluster %s was removed while it started", name)
		}
		switch cluster.Phase {
		case state.Ready:
			return cluster, nil
		case state.Failed:
			return control.Cluster{}, fmt.Errorf("start cluster %s: %s\nIts resources were removed. The controller log is %s", name, cluster.Error, a.dir.Log(name))
		case state.CleanupPending:
			return control.Cluster{}, fmt.Errorf("cluster %s did not start and could not be removed; run down %s to retry: %s", name, name, cluster.Error)
		case state.Lost:
			return control.Cluster{}, fmt.Errorf("start cluster %s: %s", name, cluster.Error)
		}
		_ = pause(ctx) // The next find reports an interrupt.
	}
}
