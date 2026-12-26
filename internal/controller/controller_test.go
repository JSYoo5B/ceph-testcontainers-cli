package controller

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

type fakeCluster struct {
	mu         sync.Mutex
	terminate  []error // results of successive calls; nil afterwards
	terminated int
	consumers  []string
	// block makes CreateClient wait for its context.
	block   bool
	blocked chan struct{}
}

func (f *fakeCluster) Facts() control.Facts                { return control.Facts{FSID: "fsid"} }
func (f *fakeCluster) Status(context.Context) control.Ceph { return control.Ceph{Health: "HEALTH_OK"} }
func (f *fakeCluster) Clients() []string                   { return []string{"client.app"} }
func (f *fakeCluster) CreateClient(ctx context.Context, _ control.ClientRequest) error {
	if f.block {
		close(f.blocked)
		<-ctx.Done()
	}
	return ctx.Err()
}
func (f *fakeCluster) Connection(_ context.Context, name string) (control.Connection, error) {
	return control.Connection{Entity: name, Conf: []byte("conf"), Keyring: []byte("key")}, nil
}
func (f *fakeCluster) AdminConnection(context.Context) (control.Connection, error) {
	return control.Connection{Entity: "client.admin"}, nil
}
func (f *fakeCluster) Consumers(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.consumers, nil
}
func (f *fakeCluster) Terminate(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terminated++
	if len(f.terminate) == 0 {
		return nil
	}
	err := f.terminate[0]
	f.terminate = f.terminate[1:]
	return err
}

type running struct {
	t       *testing.T
	dir     state.Dir
	client  *control.Client
	signals chan os.Signal
	done    chan error
}

func run(t *testing.T, timeout time.Duration, start StartFunc) *running {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "ctcli")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv(state.HomeEnv, home)
	dir, err := state.Open()
	if err != nil {
		t.Fatal(err)
	}
	r := &running{t: t, dir: dir, client: control.NewClient(dir.Socket("dev"), "id"), signals: make(chan os.Signal, 1), done: make(chan error, 1)}
	c := New(dir, state.Record{Name: "dev", ID: "id", Phase: state.Starting}, start)
	go func() { r.done <- c.Run(timeout, r.signals) }()
	return r
}

func (r *running) waitPhase(want state.Phase) control.Cluster {
	r.t.Helper()
	var got control.Cluster
	var err error
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if got, err = r.client.Status(r.t.Context(), true); err == nil && got.Phase == want {
			return got
		}
	}
	r.t.Fatalf("phase = %q (%v), want %q", got.Phase, err, want)
	return got
}

func (r *running) waitExit() {
	r.t.Helper()
	select {
	case err := <-r.done:
		if err != nil {
			r.t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		r.t.Fatal("controller did not exit")
	}
}

func (r *running) wantRemoved() {
	r.t.Helper()
	r.waitExit()
	if _, err := r.dir.Load("dev"); !errors.Is(err, state.ErrNotFound) {
		r.t.Fatalf("record after removal: %v", err)
	}
}

func started(cluster *fakeCluster) StartFunc {
	return func(context.Context) (Cluster, error) { return cluster, nil }
}

func TestReadyClusterServesAndGoesDown(t *testing.T) {
	cluster := &fakeCluster{}
	r := run(t, time.Minute, started(cluster))
	status := r.waitPhase(state.Ready)
	if status.FSID != "fsid" || status.Ceph == nil || status.Ceph.Health != "HEALTH_OK" || len(status.Clients) != 1 {
		t.Fatalf("status = %+v", status)
	}
	connection, err := r.client.Connection(t.Context(), "client.app")
	if err != nil || connection.Entity != "client.app" || string(connection.Conf) != "conf" || string(connection.Keyring) != "key" {
		t.Fatalf("connection of %s: %v", connection.Entity, err)
	}
	if err := r.client.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.wantRemoved()
	if cluster.terminated != 1 {
		t.Fatalf("terminated %d times", cluster.terminated)
	}
}

func TestRequestForAnotherClusterIsRefused(t *testing.T) {
	cluster := &fakeCluster{}
	r := run(t, time.Minute, started(cluster))
	r.waitPhase(state.Ready)
	if err := control.NewClient(r.dir.Socket("dev"), "older").Down(t.Context()); err == nil {
		t.Fatal("a request for an older cluster was accepted")
	}
	r.waitPhase(state.Ready)
	r.signals <- syscall.SIGTERM
	r.wantRemoved()
}

func TestFailedStartIsCleanedAndReported(t *testing.T) {
	cluster := &fakeCluster{}
	r := run(t, time.Minute, func(context.Context) (Cluster, error) { return cluster, errors.New("no image") })
	r.waitExit()
	record, err := r.dir.Load("dev")
	if err != nil || record.Phase != state.Failed || record.Error != "no image" {
		t.Fatalf("record = %+v, %v", record, err)
	}
	if cluster.terminated != 1 {
		t.Fatalf("partial cluster terminated %d times", cluster.terminated)
	}
}

func TestStartTimeoutIsNamed(t *testing.T) {
	r := run(t, time.Millisecond, func(ctx context.Context) (Cluster, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	r.waitExit()
	record, err := r.dir.Load("dev")
	if err != nil || record.Phase != state.Failed || !strings.Contains(record.Error, "not ready within 1ms") {
		t.Fatalf("record = %+v, %v", record, err)
	}
}

func TestDownInterruptsStart(t *testing.T) {
	cluster := &fakeCluster{}
	r := run(t, time.Minute, func(ctx context.Context) (Cluster, error) {
		<-ctx.Done()
		return cluster, ctx.Err()
	})
	r.waitPhase(state.Starting)
	if err := r.client.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.wantRemoved()
	if cluster.terminated != 1 {
		t.Fatalf("partial cluster terminated %d times", cluster.terminated)
	}
}

func TestFailedCleanupKeepsClusterForRetry(t *testing.T) {
	cluster := &fakeCluster{terminate: []error{errors.New("network busy")}}
	r := run(t, time.Minute, started(cluster))
	r.waitPhase(state.Ready)
	if err := r.client.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := r.waitPhase(state.CleanupPending); status.Error != "network busy" {
		t.Fatalf("error = %q", status.Error)
	}
	if _, err := r.client.Connection(t.Context(), "client.app"); err == nil {
		t.Fatal("handed out files of a half removed cluster")
	}
	if err := r.client.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.wantRemoved()
	if cluster.terminated != 2 {
		t.Fatalf("terminated %d times", cluster.terminated)
	}
}

func TestDownLeavesClusterInUse(t *testing.T) {
	cluster := &fakeCluster{consumers: []string{"my-app"}}
	r := run(t, time.Minute, started(cluster))
	r.waitPhase(state.Ready)
	if err := r.client.Down(t.Context()); err == nil || !strings.Contains(err.Error(), "my-app") {
		t.Fatalf("Down = %v", err)
	}
	r.waitPhase(state.Ready)
	cluster.mu.Lock()
	cluster.consumers = nil
	cluster.mu.Unlock()
	if err := r.client.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.wantRemoved()
}

func TestDownEndsRunningRequests(t *testing.T) {
	cluster := &fakeCluster{block: true, blocked: make(chan struct{})}
	r := run(t, time.Minute, started(cluster))
	r.waitPhase(state.Ready)
	result := make(chan error, 1)
	go func() { result <- r.client.CreateClient(context.Background(), control.ClientRequest{Name: "app"}) }()
	<-cluster.blocked
	if err := r.client.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil {
		t.Fatal("the interrupted request reported success")
	}
	r.wantRemoved()
}
