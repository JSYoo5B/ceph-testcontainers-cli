// Package controller owns one cluster from its start to the confirmed removal
// of its resources.
package controller

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

const (
	terminateBudget = 5 * time.Minute
	mutationBudget  = 3 * time.Minute
)

// Cluster is what a controller needs from a running cluster.
type Cluster interface {
	Facts() control.Facts
	Status(ctx context.Context) control.Ceph
	Clients() []string
	CreateClient(ctx context.Context, request control.ClientRequest) error
	Connection(ctx context.Context, name string) (control.Connection, error)
	AdminConnection(ctx context.Context) (control.Connection, error)
	// Consumers names containers of others that still use the cluster.
	Consumers(ctx context.Context) ([]string, error)
	// Terminate can be called again after an error.
	Terminate(ctx context.Context) error
}

// StartFunc starts the cluster. A Cluster returned with an error must be
// terminated.
type StartFunc func(ctx context.Context) (Cluster, error)

// Controller runs one cluster and answers the commands about it.
type Controller struct {
	dir   state.Dir
	start StartFunc

	// stop wakes the main loop after a phase change to Stopping.
	stop chan struct{}
	// work ends when the removal is requested. It bounds the start and every
	// request that uses the cluster.
	work       context.Context
	cancelWork context.CancelFunc

	mu      sync.Mutex
	record  state.Record
	cluster Cluster
	facts   *control.Facts
	// requests counts calls that use the cluster. None begins after the phase
	// has left Ready.
	requests sync.WaitGroup
}

// New prepares a controller. The process must own the name of the record.
func New(dir state.Dir, record state.Record, start StartFunc) *Controller {
	work, cancel := context.WithCancel(context.Background())
	return &Controller{dir: dir, record: record, start: start, stop: make(chan struct{}, 1), work: work, cancelWork: cancel}
}

// Run returns after the resources of the cluster were removed. Every value
// from terminate requests the removal, like the down command.
func (c *Controller) Run(startTimeout time.Duration, terminate <-chan os.Signal) error {
	// The record must exist before any resource does.
	if err := c.dir.Save(c.record); err != nil {
		return err
	}
	// The process owns the name, so a socket found here belongs to nobody.
	socket := c.dir.Socket(c.record.Name)
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	server := control.NewServer(c.record.ID, c)
	go func() { log.Printf("control socket: %v", server.Serve(listener)) }()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case signal := <-terminate:
				log.Printf("received %v", signal)
				c.requestStop()
			case <-done:
				return
			}
		}
	}()

	startErr := c.startCluster(startTimeout)
	if startErr == nil {
		<-c.stop
	}
	c.cancelWork()
	c.requests.Wait()
	c.removeCluster()

	// Commands learn the outcome from the record once the socket is closed.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("close control socket: %v", err)
	}
	if startErr != nil {
		return c.update(func(record *state.Record) {
			record.Phase, record.Error = state.Failed, startErr.Error()
		})
	}
	return c.dir.Remove(c.record.Name)
}

// startCluster returns nil when a removal was requested, also when that
// interrupted the start.
func (c *Controller) startCluster(timeout time.Duration) error {
	ctx, cancel := context.WithTimeoutCause(c.work, timeout, fmt.Errorf("the cluster was not ready within %s", timeout))
	defer cancel()
	cluster, err := c.start(ctx)
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("%w: %w", context.Cause(ctx), err)
	}
	c.mu.Lock()
	c.cluster = cluster
	if cluster != nil && err == nil {
		facts := cluster.Facts()
		c.facts = &facts
	}
	stopping := c.record.Phase == state.Stopping
	c.mu.Unlock()
	if stopping {
		return nil
	}
	if err != nil {
		log.Printf("start failed: %v", err)
		c.logUpdate(func(record *state.Record) { record.Phase, record.Error = state.Stopping, err.Error() })
		return err
	}
	log.Print("cluster is ready")
	c.logUpdate(func(record *state.Record) {
		// A removal requested since the check above wins.
		if record.Phase == state.Starting {
			record.Phase = state.Ready
		}
	})
	return nil
}

// removeCluster returns once Terminate has succeeded. After a failure it keeps
// the handles and waits for the next request.
func (c *Controller) removeCluster() {
	if c.cluster == nil {
		return
	}
	for {
		ctx, cancel := context.WithTimeout(context.Background(), terminateBudget)
		err := c.cluster.Terminate(ctx)
		cancel()
		if err == nil {
			return
		}
		log.Printf("cleanup failed: %v", err)
		c.logUpdate(func(record *state.Record) { record.Phase, record.Error = state.CleanupPending, err.Error() })
		<-c.stop
	}
}

// requestStop starts the removal unless one is running.
func (c *Controller) requestStop() {
	c.logUpdate(func(record *state.Record) {
		if record.Phase == state.Stopping {
			return
		}
		record.Phase, record.Error = state.Stopping, ""
		c.cancelWork()
		select {
		case c.stop <- struct{}{}:
		default: // The main loop has not taken the previous wake-up yet.
		}
	})
}

func (c *Controller) update(change func(*state.Record)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	change(&c.record)
	return c.dir.Save(c.record)
}

// logUpdate is for changes that hold even if the file cannot be written:
// commands ask the controller first.
func (c *Controller) logUpdate(change func(*state.Record)) {
	if err := c.update(change); err != nil {
		log.Printf("save record: %v", err)
	}
}

// use admits a request to the ready cluster. The returned context ends with
// ctx or when the removal is requested; call release when done.
func (c *Controller) use(ctx context.Context) (_ Cluster, _ context.Context, release func(), _ error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.record.Phase != state.Ready {
		return nil, nil, nil, fmt.Errorf("%w: the cluster is %s", control.ErrConflict, c.record.Phase)
	}
	c.requests.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	detach := context.AfterFunc(c.work, cancel)
	return c.cluster, ctx, func() { detach(); cancel(); c.requests.Done() }, nil
}

// Status implements control.Service.
func (c *Controller) Status(ctx context.Context, live bool) control.Cluster {
	c.mu.Lock()
	status := control.Cluster{Record: c.record, Facts: c.facts}
	c.mu.Unlock()
	cluster, ctx, release, err := c.use(ctx)
	if err != nil {
		return status
	}
	defer release()
	status.Clients = cluster.Clients()
	if live {
		ceph := cluster.Status(ctx)
		status.Ceph = &ceph
	}
	return status
}

// CreateClient implements control.Service. It finishes even if the command
// that asked for it is gone, so that the new identity is not forgotten.
func (c *Controller) CreateClient(ctx context.Context, request control.ClientRequest) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mutationBudget)
	defer cancel()
	cluster, ctx, release, err := c.use(ctx)
	if err != nil {
		return err
	}
	defer release()
	return cluster.CreateClient(ctx, request)
}

// Connection implements control.Service.
func (c *Controller) Connection(ctx context.Context, name string) (control.Connection, error) {
	cluster, ctx, release, err := c.use(ctx)
	if err != nil {
		return control.Connection{}, err
	}
	defer release()
	return cluster.Connection(ctx, name)
}

// AdminConnection implements control.Service.
func (c *Controller) AdminConnection(ctx context.Context) (control.Connection, error) {
	cluster, ctx, release, err := c.use(ctx)
	if err != nil {
		return control.Connection{}, err
	}
	defer release()
	return cluster.AdminConnection(ctx)
}

// Down implements control.Service. It leaves a ready cluster alone while
// containers of others are attached to it.
func (c *Controller) Down(ctx context.Context) error {
	if cluster, ctx, release, err := c.use(ctx); err == nil {
		names, err := cluster.Consumers(ctx)
		release()
		if err != nil {
			return fmt.Errorf("look for attached containers: %w", err)
		}
		if len(names) > 0 {
			return fmt.Errorf("%w: remove these containers from the cluster network first: %s", control.ErrConflict, strings.Join(names, ", "))
		}
	}
	c.requestStop()
	return nil
}
