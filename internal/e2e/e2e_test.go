// Package e2e runs the built program against Docker. Every command is a
// process of its own, as it is for a user.
package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// imageEnv selects the Ceph image and enables these tests.
const imageEnv = "CEPH_TESTCONTAINERS_E2E_IMAGE"

const document = `cephtestcontainers: v1
Cluster:
  Pools:
    - Name: data
      Application: rados
    - Name: other
      Application: rados
`

type cluster struct {
	Phase         string `json:"phase"`
	Error         string `json:"error"`
	FSID          string `json:"fsid"`
	SessionID     string `json:"sessionID"`
	ControllerPID int    `json:"controllerPID"`
	Network       struct {
		Name string `json:"name"`
	} `json:"network"`
	Ceph struct {
		Health string `json:"health"`
		OSDsUp int    `json:"osdsUp"`
	} `json:"ceph"`
}

type program struct {
	path, home, image string
}

func build(t *testing.T) program {
	t.Helper()
	image := os.Getenv(imageEnv)
	if image == "" {
		t.Skipf("set %s to a Ceph image to run this test", imageEnv)
	}
	// A short path, because the control socket lives below it.
	home, err := os.MkdirTemp("/tmp", "ctcli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	path := filepath.Join(home, "ceph-testcontainers")
	if output, err := exec.Command("go", "build", "-o", path, "../../cmd/ceph-testcontainers").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	return program{path: path, home: home, image: image}
}

func (p program) try(args ...string) (string, error) {
	command := exec.Command(p.path, args...)
	command.Env = append(os.Environ(), "CEPH_TESTCONTAINERS_HOME="+filepath.Join(p.home, "state"))
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%v: %w\n%s", args, err, stderr.String())
	}
	return stdout.String(), nil
}

func (p program) run(t *testing.T, args ...string) string {
	t.Helper()
	output, err := p.try(args...)
	if err != nil {
		t.Fatal(err)
	}
	return output
}

// up starts clusters side by side.
func (p program) up(t *testing.T, names ...string) []cluster {
	t.Helper()
	file := filepath.Join(t.TempDir(), "cluster.yaml")
	if err := os.WriteFile(file, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	outputs, errs := make([]string, len(names)), make([]error, len(names))
	var starts sync.WaitGroup
	for i, name := range names {
		t.Cleanup(func() {
			if _, err := p.try("status", name); err == nil {
				if _, err := p.try("down", name); err != nil {
					t.Error(err)
				}
			}
		})
		starts.Go(func() {
			outputs[i], errs[i] = p.try("up", name, "-f", file, "--image", p.image, "--json")
		})
	}
	starts.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	clusters := make([]cluster, len(names))
	for i, output := range outputs {
		clusters[i] = parse(t, output)
	}
	return clusters
}

func (p program) status(t *testing.T, name string) cluster {
	t.Helper()
	return parse(t, p.run(t, "status", name, "--json"))
}

func parse(t *testing.T, output string) cluster {
	t.Helper()
	var c cluster
	if err := json.Unmarshal([]byte(output), &c); err != nil {
		t.Fatalf("%v in %s", err, output)
	}
	return c
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	command := exec.Command("docker", args...)
	// Docker prints warnings on standard error also when it succeeds.
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("docker %v: %v\n%s%s", args, err, output, stderr.String())
	}
	return strings.TrimSpace(string(output))
}

// resources lists what the engine still has of a session. Ryuk outlives a
// removed cluster by a few seconds and is left out.
func resources(t *testing.T, session string) []string {
	t.Helper()
	filter := "label=org.testcontainers.sessionId=" + session
	var found []string
	for _, args := range [][]string{
		{"ps", "-a", "--filter", filter, "--format", "{{.Names}}"},
		{"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
		{"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
	} {
		for _, name := range strings.Fields(docker(t, args...)) {
			if !strings.HasPrefix(name, "reaper_") {
				found = append(found, args[0]+" "+name)
			}
		}
	}
	return found
}

func TestClusterOutlivesCommands(t *testing.T) {
	p := build(t)

	t.Run("lifecycle", func(t *testing.T) {
		t.Parallel()
		started := p.up(t, "life")[0]
		if len(resources(t, started.SessionID)) == 0 {
			t.Fatal("the session label finds nothing, so it cannot prove a removal")
		}
		status := p.status(t, "life")
		if status.Phase != "ready" || status.FSID == "" || status.FSID != started.FSID || status.Ceph.OSDsUp != 2 {
			t.Fatalf("status = %+v", status)
		}
		if _, err := p.try("up", "life", "--image", p.image); err == nil {
			t.Fatal("a second up took over the name")
		}

		p.run(t, "client", "create", "life", "app", "--mon", "allow r", "--osd", "allow rw pool=data")
		files := filepath.Join(p.home, "conn")
		p.run(t, "connection", "life", "--client", "app", "--output-dir", files, "--mount-dir", "/etc/ceph")
		rados := func(script string) string {
			return docker(t, "run", "--rm", "--network", status.Network.Name, "-v", files+":/etc/ceph:ro",
				"--entrypoint", "bash", p.image, "-ec", script)
		}
		sum := rados(`head -c 5000000 /dev/urandom >/tmp/in; rados --id app -p data put object /tmp/in; sha256sum </tmp/in`)
		if got := rados(`rados --id app -p data get object /tmp/out; sha256sum </tmp/out`); got != sum {
			t.Fatalf("read %s, wrote %s", got, sum)
		}
		denied := rados(`if rados --id app -p other put object /etc/hostname 2>&1; then echo WRITTEN; fi`)
		if strings.Contains(denied, "WRITTEN") || !strings.Contains(denied, "Operation not permitted") {
			t.Fatalf("write to a forbidden pool: %s", denied)
		}

		consumer := docker(t, "run", "-d", "--rm", "--init", "--network", status.Network.Name, "--entrypoint", "sleep", p.image, "600")
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", consumer).Run() })
		if _, err := p.try("down", "life"); err == nil {
			t.Fatal("down removed a cluster that a container was using")
		}
		if again := p.status(t, "life"); again.Phase != "ready" || again.Ceph.OSDsUp != 2 {
			t.Fatalf("refused down changed the cluster: %+v", again)
		}
		docker(t, "network", "disconnect", status.Network.Name, consumer)
		p.run(t, "down", "life")
		if left := resources(t, started.SessionID); len(left) > 0 {
			t.Fatalf("down left %v", left)
		}
		if running := docker(t, "inspect", "--format", "{{.State.Running}}", consumer); running != "true" {
			t.Fatal("down touched a container of somebody else")
		}
		if _, err := p.try("status", "life"); err == nil {
			t.Fatal("the removed cluster is still listed")
		}
	})

	t.Run("dead controller", func(t *testing.T) {
		t.Parallel()
		clusters := p.up(t, "victim", "other")
		victim, other := clusters[0], clusters[1]
		if victim.SessionID == other.SessionID {
			t.Fatal("two clusters share a Testcontainers session")
		}
		if err := syscall.Kill(victim.ControllerPID, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for p.status(t, "victim").Phase != "lost" {
			if time.Now().After(deadline) {
				t.Fatalf("status = %+v", p.status(t, "victim"))
			}
			time.Sleep(100 * time.Millisecond)
		}
		p.run(t, "down", "victim")
		if left := resources(t, victim.SessionID); len(left) > 0 {
			t.Fatalf("down reported success but left %v", left)
		}
		if status := p.status(t, "other"); status.Phase != "ready" || status.FSID != other.FSID || status.Ceph.OSDsUp != 2 {
			t.Fatalf("the other cluster was affected: %+v", status)
		}
	})

	t.Run("failed start", func(t *testing.T) {
		t.Parallel()
		if _, err := p.try("up", "broken", "--image", "localhost:1/missing/ceph:none"); err == nil {
			t.Fatal("up succeeded without an image")
		}
		status := p.status(t, "broken")
		if status.Phase != "failed" || status.Error == "" {
			t.Fatalf("status = %+v", status)
		}
		if left := resources(t, status.SessionID); len(left) > 0 {
			t.Fatalf("failed start left %v", left)
		}
		p.run(t, "down", "broken")
	})
}
