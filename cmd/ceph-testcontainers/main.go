// Command ceph-testcontainers prepares disposable Ceph clusters that outlive
// the command that started them.
package main

import (
	"os"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/cli"
)

func main() {
	os.Exit(cli.Main())
}
