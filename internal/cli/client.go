package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
)

func (a *app) client() *cobra.Command {
	parent := &cobra.Command{Use: "client", Short: "Manage Cephx identities for your tests"}
	var request control.ClientRequest
	create := &cobra.Command{
		Use:   "create CLUSTER CLIENT",
		Short: "Create an identity that has only the given capabilities",
		Example: `  ceph-testcontainers client create dev app --mon 'allow r' --osd 'allow rw pool=data'
  ceph-testcontainers client create dev block --mon 'profile rbd' --osd 'profile rbd pool=volumes'`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			request.Name = args[1]
			if request.Mon+request.OSD+request.MGR+request.MDS == "" {
				return errors.New("give at least one of --mon, --osd, --mgr and --mds")
			}
			_, client, err := a.ready(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := client.CreateClient(cmd.Context(), request); err != nil {
				return err
			}
			fmt.Fprintf(a.err, "Created %s in cluster %s\n", args[1], args[0])
			return nil
		},
	}
	flags := create.Flags()
	flags.StringVar(&request.Mon, "mon", "", "monitor capability")
	flags.StringVar(&request.OSD, "osd", "", "OSD capability")
	flags.StringVar(&request.MGR, "mgr", "", "manager capability")
	flags.StringVar(&request.MDS, "mds", "", "MDS capability")
	parent.AddCommand(create)
	return parent
}
