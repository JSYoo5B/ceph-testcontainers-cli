package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/controller"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/fixture"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

const controllerCommand = "internal-controller"

// controller is the process that up leaves behind.
func (a *app) controller() *cobra.Command {
	return &cobra.Command{
		Use:    controllerCommand,
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			signals := make(chan os.Signal, 1)
			signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
			signal.Ignore(syscall.SIGHUP)

			var spec launchSpec
			if err := json.NewDecoder(cmd.InOrStdin()).Decode(&spec); err != nil {
				return fmt.Errorf("read start request: %w", err)
			}
			// The first extra file is the claim on the name. It ends with this
			// process, so programs that Docker libraries run must not keep it.
			syscall.CloseOnExec(3)
			// Testcontainers derived the session from the parent when this
			// process started. An orphan would share the session, and the Ryuk
			// container, with every other orphan.
			if os.Getppid() != spec.ParentPID {
				return errors.New("the command that requested the cluster is gone")
			}

			record := spec.Record
			record.ControllerPID = os.Getpid()
			record.SessionID = fixture.SessionID()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			engine, err := fixture.EngineID(ctx)
			cancel()
			if err != nil {
				record.Phase, record.Error = state.Failed, err.Error()
				return errors.Join(err, a.dir.Save(record))
			}
			record.EngineID = engine
			start := func(ctx context.Context) (controller.Cluster, error) {
				cluster, err := fixture.Start(ctx, spec.Cluster)
				if cluster == nil {
					return nil, err // not an interface that holds a nil pointer
				}
				return cluster, err
			}
			return controller.New(a.dir, record, start).Run(spec.Timeout, signals)
		},
	}
}
