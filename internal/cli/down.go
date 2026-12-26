package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/fixture"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

func (a *app) down() *cobra.Command {
	var timeout time.Duration
	command := &cobra.Command{
		Use:   "down NAME",
		Short: "Remove a cluster and wait until its resources are gone",
		Long: `Remove a cluster and wait until its resources are gone.

Remove your own containers from the cluster network first. When some resources
cannot be removed, the cluster stays listed and down can be repeated.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			if err := a.remove(ctx, args[0]); err != nil {
				if ctx.Err() != nil {
					err = fmt.Errorf("stopped waiting for the removal of cluster %s: %w", args[0], err)
				}
				return err
			}
			fmt.Fprintf(a.err, "Removed cluster %s\n", args[0])
			return nil
		},
	}
	command.Flags().DurationVar(&timeout, "timeout", 6*time.Minute, "how long to wait; the removal continues afterwards")
	return command
}

func (a *app) remove(ctx context.Context, name string) error {
	target, client, err := a.find(ctx, name, false)
	if err != nil {
		return err
	}
	switch target.Phase {
	case state.Failed, state.Lost:
		return a.forget(ctx, target.Record)
	case state.Unreachable:
		return fmt.Errorf("the controller of cluster %s (PID %d) does not answer; nothing was removed: %s", name, target.ControllerPID, target.Error)
	}
	// A lost reply is not a refusal. The loop below finds out what happened.
	if err := client.Down(ctx); err != nil && !errors.Is(err, control.ErrUnreachable) {
		return err
	}
	for {
		current, _, err := a.find(ctx, name, false)
		if errors.Is(err, state.ErrNotFound) || err == nil && current.ID != target.ID {
			return nil
		}
		if err != nil {
			return err
		}
		switch current.Phase {
		case state.CleanupPending:
			return fmt.Errorf("some resources of cluster %s remain; repeat down to retry: %s", name, current.Error)
		case state.Failed, state.Lost:
			return a.forget(ctx, current.Record)
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
}

// forget deletes the record of a cluster without a controller. When the
// controller died, Ryuk removes the resources. This only watches it, because a
// label alone does not prove that a resource may be deleted.
func (a *app) forget(ctx context.Context, record state.Record) error {
	claim, err := a.dir.Claim(record.Name)
	if err != nil {
		return err
	}
	defer claim.Close()
	current, err := a.dir.Load(record.Name)
	if errors.Is(err, state.ErrNotFound) || err == nil && current.ID != record.ID {
		return nil // Another command finished first.
	}
	if err != nil {
		return err
	}
	// A record without a session comes from before the first resource.
	if current.Phase != state.Failed && current.SessionID != "" {
		if err := waitForRyuk(ctx, current); err != nil {
			return err
		}
	}
	return a.dir.Remove(record.Name)
}

func waitForRyuk(ctx context.Context, record state.Record) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var left []string
	for {
		found, err := fixture.Leftovers(ctx, record.EngineID, record.SessionID)
		if err == nil && len(found) == 0 {
			return nil
		}
		if err == nil {
			left = found
			err = pause(ctx)
		}
		if ctx.Err() != nil && len(left) > 0 {
			return fmt.Errorf("the controller of cluster %s died and Ryuk did not remove everything; delete these resources, then repeat down:\n  %s", record.Name, strings.Join(left, "\n  "))
		}
		if err != nil {
			return fmt.Errorf("check for resources of cluster %s: %w", record.Name, err)
		}
	}
}
