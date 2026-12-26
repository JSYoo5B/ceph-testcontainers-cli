package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

func (a *app) list() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List clusters",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			names, err := a.dir.Names()
			if err != nil {
				return err
			}
			clusters := []control.Cluster{}
			for _, name := range names {
				cluster, _, err := a.find(cmd.Context(), name, false)
				if errors.Is(err, state.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				clusters = append(clusters, cluster)
			}
			if a.json {
				return a.printJSON(clusters)
			}
			table := tabwriter.NewWriter(a.out, 0, 0, 3, ' ', 0)
			fmt.Fprintln(table, "NAME\tPHASE\tNETWORK\tCREATED")
			for _, cluster := range clusters {
				fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", cluster.Name, cluster.Phase, network(cluster), cluster.CreatedAt.Local().Format(time.DateTime))
			}
			return table.Flush()
		},
	}
}

func (a *app) status() *cobra.Command {
	return &cobra.Command{
		Use:   "status NAME",
		Short: "Show a cluster and what Ceph reports about it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster, _, err := a.find(cmd.Context(), args[0], true)
			if err != nil {
				return err
			}
			return a.printCluster(cluster)
		},
	}
}

func network(cluster control.Cluster) string {
	switch {
	case cluster.Facts == nil:
		return "-"
	case cluster.Network.Name == "":
		return cluster.Network.Mode
	}
	return cluster.Network.Name
}

func (a *app) printCluster(cluster control.Cluster) error {
	if a.json {
		return a.printJSON(cluster)
	}
	table := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	row := func(label, value string) {
		if value != "" {
			fmt.Fprintf(table, "%s:\t%s\n", label, value)
		}
	}
	row("Name", cluster.Name)
	row("Phase", string(cluster.Phase))
	row("Error", cluster.Error)
	if cluster.Facts != nil {
		row("FSID", cluster.FSID)
		row("Version", cluster.CephVersion)
		row("Network", network(cluster))
	}
	row("Clients", strings.Join(cluster.Clients, ", "))
	if ceph := cluster.Ceph; ceph != nil && ceph.Error != "" {
		row("Ceph", "no answer: "+ceph.Error)
	} else if ceph != nil {
		row("Ceph", ceph.Health)
		row("OSDs", fmt.Sprintf("%d total, %d up, %d in", ceph.OSDs, ceph.OSDsUp, ceph.OSDsIn))
	}
	return table.Flush()
}
