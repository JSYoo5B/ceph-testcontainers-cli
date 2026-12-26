package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
)

// exported is what the connection command prints. The keyring stays in its
// file.
type exported struct {
	Cluster string          `json:"cluster"`
	FSID    string          `json:"fsid"`
	Entity  string          `json:"entity"`
	Network control.Network `json:"network"`
	Conf    string          `json:"conf"`
	Keyring string          `json:"keyring"`
}

func (a *app) connection() *cobra.Command {
	var (
		clientName, output, mount string
		admin                     bool
	)
	command := &cobra.Command{
		Use:   "connection NAME",
		Short: "Write ceph.conf and the keyring of one identity",
		Long: `Write ceph.conf and the keyring of one identity to a new directory.

The keyring is a credential. The files are yours: down does not delete them.

ceph.conf names the keyring by its path. When a container mounts the directory
elsewhere, give that location with --mount-dir.`,
		Example: `  ceph-testcontainers connection dev --client app --output-dir ./dev-ceph
  ceph-testcontainers connection dev --client app --output-dir ./dev-ceph --mount-dir /etc/ceph`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := filepath.Abs(output)
			if err != nil {
				return err
			}
			if mount == "" {
				mount = target
			}
			if err := checkConfPath(mount); err != nil {
				return err
			}
			cluster, client, err := a.ready(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			var files control.Connection
			if admin {
				files, err = client.AdminConnection(cmd.Context())
			} else {
				files, err = client.Connection(cmd.Context(), clientName)
			}
			if err != nil {
				return err
			}
			keyring := "ceph." + files.Entity + ".keyring"
			conf := confWithKeyring(files, filepath.Join(mount, keyring))
			if err := writeTogether(target, map[string][]byte{"ceph.conf": conf, keyring: files.Keyring}); err != nil {
				return err
			}
			result := exported{
				Cluster: cluster.Name, FSID: cluster.FSID, Entity: files.Entity, Network: cluster.Network,
				Conf: filepath.Join(target, "ceph.conf"), Keyring: filepath.Join(target, keyring),
			}
			if a.json {
				return a.printJSON(result)
			}
			_, err = fmt.Fprintf(a.out, "Entity:   %s\nNetwork:  %s\nConf:     %s\nKeyring:  %s\n", result.Entity, network(cluster), result.Conf, result.Keyring)
			return err
		},
	}
	flags := command.Flags()
	flags.StringVar(&clientName, "client", "", "identity from client create")
	flags.BoolVar(&admin, "admin", false, "use client.admin, which has full control of the cluster")
	flags.StringVar(&output, "output-dir", "", "directory to create; it may exist if it is empty")
	flags.StringVar(&mount, "mount-dir", "", "directory where the client will see the files (default: the output directory)")
	command.MarkFlagsOneRequired("client", "admin")
	command.MarkFlagsMutuallyExclusive("client", "admin")
	if err := command.MarkFlagRequired("output-dir"); err != nil {
		panic(err)
	}
	return command
}

// checkConfPath refuses paths that ceph.conf would read differently: comment
// signs, quotes, escapes and $ variables.
func checkConfPath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("--mount-dir %q must be absolute", path)
	}
	if strings.ContainsAny(path, "#;\"'\\$") || strings.ContainsFunc(path, unicode.IsControl) {
		return fmt.Errorf("ceph.conf cannot name a keyring in %q; choose another directory or use --mount-dir", path)
	}
	return nil
}

func confWithKeyring(files control.Connection, path string) []byte {
	setting := []byte("keyring = " + path)
	if files.KeyringPath != "" {
		if old := []byte("keyring = " + files.KeyringPath); bytes.Contains(files.Conf, old) {
			return bytes.ReplaceAll(files.Conf, old, setting)
		}
	}
	return fmt.Appendf(nil, "%s\n\n[%s]\n%s\n", bytes.TrimRight(files.Conf, "\n"), files.Entity, setting)
}

// writeTogether makes all files appear at once in a new directory that only
// the user can read.
func writeTogether(target string, files map[string][]byte) (err error) {
	entries, err := os.ReadDir(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("output directory %s is not empty", target)
	}
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	// MkdirTemp creates the directory with mode 0700.
	staging, err := os.MkdirTemp(parent, ".ceph-testcontainers-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(staging))
		}
	}()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(staging, name), data, 0o600); err != nil {
			return err
		}
	}
	// Remove refuses a directory that was filled since the check.
	if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(staging, target)
}
