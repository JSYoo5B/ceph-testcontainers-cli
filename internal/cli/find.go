package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

// find describes the cluster that has the name now. The controller's answer
// counts most. Without one, the lock tells a dead controller from a silent
// one. The Client addresses exactly the cluster that was described.
func (a *app) find(ctx context.Context, name string, live bool) (control.Cluster, *control.Client, error) {
	if err := a.dir.CheckName(name); err != nil {
		return control.Cluster{}, nil, err
	}
	budget := 5 * time.Second
	if live {
		budget = 40 * time.Second // longer than the controller waits for Ceph
	}
	var last error
	// The cluster can finish or be replaced between two reads.
	for range 3 {
		record, err := a.dir.Load(name)
		if err != nil {
			return control.Cluster{}, nil, err
		}
		client := control.NewClient(a.dir.Socket(name), record.ID)
		requestCtx, cancel := context.WithTimeout(ctx, budget)
		cluster, err := client.Status(requestCtx, live)
		cancel()
		if err == nil {
			return cluster, client, nil
		}
		if ctx.Err() != nil {
			return control.Cluster{}, nil, ctx.Err()
		}
		last = err
		if !errors.Is(err, control.ErrUnreachable) {
			continue
		}
		locked, lockErr := a.dir.Locked(name)
		if lockErr != nil {
			return control.Cluster{}, nil, lockErr
		}
		current, loadErr := a.dir.Load(name)
		if loadErr != nil {
			return control.Cluster{}, nil, loadErr
		}
		if current.ID != record.ID {
			continue
		}
		switch {
		case locked && current.ControllerPID == 0:
			// The controller has not opened its socket yet.
		case locked:
			current.Phase, current.Error = state.Unreachable, err.Error()
		case current.Phase != state.Failed:
			current.Phase, current.Error = state.Lost, "the controller died; see "+a.dir.Log(name)
		}
		return control.Cluster{Record: current}, client, nil
	}
	return control.Cluster{}, nil, fmt.Errorf("cluster %s keeps changing: %w", name, last)
}

// ready is find for commands that need a usable cluster.
func (a *app) ready(ctx context.Context, name string) (control.Cluster, *control.Client, error) {
	cluster, client, err := a.find(ctx, name, false)
	if err == nil && cluster.Phase != state.Ready {
		err = fmt.Errorf("cluster %s is %s", name, cluster.Phase)
		if cluster.Error != "" {
			err = fmt.Errorf("%w: %s", err, cluster.Error)
		}
	}
	return cluster, client, err
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(300 * time.Millisecond):
		return nil
	}
}
