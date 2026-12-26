// Package control is the protocol between a command and the controller of one
// cluster: JSON over HTTP on a Unix socket that only the user can reach.
package control

import (
	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/state"
)

// ClusterIDHeader carries the ID of the cluster a request is meant for. The
// controller refuses another ID, so a request never reaches a later cluster
// that took over the name.
const ClusterIDHeader = "Ceph-Testcontainers-Cluster-Id"

// Cluster is what commands print about a cluster. It holds no credentials.
type Cluster struct {
	state.Record
	*Facts
	// Clients are the identities created through this tool.
	Clients []string `json:"clients,omitempty"`
	// Ceph is present only when it was requested from a ready cluster.
	Ceph *Ceph `json:"ceph,omitempty"`
}

// Facts do not change while the cluster runs.
type Facts struct {
	FSID        string  `json:"fsid"`
	CephVersion string  `json:"cephVersion"`
	Network     Network `json:"network"`
}

// Network says where a client must run to reach the daemons.
type Network struct {
	// Mode is bridge or host.
	Mode string `json:"mode"`
	// Name is the Docker network to join in bridge mode.
	Name string `json:"name,omitempty"`
}

// Ceph is the state that Ceph itself reported. It is separate from the phase:
// a controller can answer while its Ceph cluster does not.
type Ceph struct {
	Error            string `json:"error,omitempty"`
	Health           string `json:"health,omitempty"`
	ManagerAvailable bool   `json:"managerAvailable"`
	OSDs             int    `json:"osds"`
	OSDsUp           int    `json:"osdsUp"`
	OSDsIn           int    `json:"osdsIn"`
}

// ClientRequest creates a Cephx identity. Capabilities are Ceph expressions,
// and an empty one grants nothing.
type ClientRequest struct {
	Name string `json:"name"`
	Mon  string `json:"mon,omitempty"`
	OSD  string `json:"osd,omitempty"`
	MGR  string `json:"mgr,omitempty"`
	MDS  string `json:"mds,omitempty"`
}

// Connection holds both files of one identity, taken in one request. Keyring
// is a credential.
type Connection struct {
	// Entity is the full Cephx name, such as client.test.
	Entity  string `json:"entity"`
	Conf    []byte `json:"conf"`
	Keyring []byte `json:"keyring"`
	// KeyringPath is the keyring location that Conf names, if it names one.
	KeyringPath string `json:"keyringPath,omitempty"`
}

type errorReply struct {
	Error string `json:"error"`
}
