// Package fixture runs the Ceph cluster of a controller through the public API
// of ceph-testcontainers-go.
package fixture

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/JSYoo5B/ceph-testcontainers-cli/internal/control"
	"github.com/JSYoo5B/ceph-testcontainers-go/ceph"
	"github.com/JSYoo5B/ceph-testcontainers-go/config"
	"github.com/testcontainers/testcontainers-go"
)

// DefaultImage runs when neither an image nor a cluster document is given.
const DefaultImage = "quay.io/ceph/ceph:v20.2.6"

// readBudget bounds one read of the cluster.
const readBudget = 30 * time.Second

// Spec describes the cluster to start.
type Spec struct {
	// Image supplies every role. Leave it empty when the document names images.
	Image string `json:"image,omitempty"`
	// Document is a ceph-testcontainers-go Cluster document, or empty.
	Document    []byte `json:"document,omitempty"`
	HostNetwork bool   `json:"hostNetwork,omitempty"`
}

// Options checks the document and returns the startup options.
func (s Spec) Options() ([]testcontainers.ContainerCustomizer, error) {
	var options []testcontainers.ContainerCustomizer
	if len(s.Document) > 0 {
		document, err := config.Decode(s.Document)
		if err != nil {
			return nil, fmt.Errorf("cluster document: %w", err)
		}
		options = append(options, document)
	}
	if s.HostNetwork {
		options = append(options, ceph.WithHostNetwork())
	}
	return options, nil
}

// Cluster is a started cluster and the identities created for its users.
type Cluster struct {
	container *ceph.Container
	observer  *ceph.Observer
	facts     control.Facts

	mu      sync.Mutex
	clients map[string]*ceph.ClientConfig
}

// Start runs the cluster and returns once clients can do I/O. A non-nil
// Cluster returned with an error owns resources and must be terminated.
func Start(ctx context.Context, spec Spec) (*Cluster, error) {
	options, err := spec.Options()
	if err != nil {
		return nil, err
	}
	container, err := ceph.Run(ctx, spec.Image, options...)
	if container == nil {
		return nil, err
	}
	cluster := &Cluster{container: container, clients: map[string]*ceph.ClientConfig{}}
	if err != nil {
		return cluster, err
	}
	return cluster, cluster.ready(ctx)
}

func (c *Cluster) ready(ctx context.Context) error {
	var err error
	if c.observer, err = ceph.Observe(c.container); err != nil {
		return err
	}
	status, err := c.observer.Status(ctx)
	if err != nil {
		return err
	}
	// Without a manager or placement groups there is nothing to wait for.
	if status.MgrMap.Available && status.PGMap.NumPGs > 0 {
		if err := c.observer.WaitForClean(ctx); err != nil {
			return fmt.Errorf("wait for clean placement groups: %w", err)
		}
	}
	facts, err := ceph.FactsOf(c.container)
	if err != nil {
		return err
	}
	c.facts = control.Facts{FSID: status.FSID, CephVersion: facts.CephVersion, Network: control.Network{Mode: "bridge", Name: facts.NetworkName}}
	if facts.UsesHostNetwork {
		c.facts.Network = control.Network{Mode: "host"}
	}
	return nil
}

// Facts returns what Start learned about the cluster.
func (c *Cluster) Facts() control.Facts { return c.facts }

// Status asks Ceph for its current state.
func (c *Cluster) Status(ctx context.Context) control.Ceph {
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	status, err := c.observer.Status(ctx)
	if err != nil {
		return control.Ceph{Error: err.Error()}
	}
	if status.FSID != c.facts.FSID {
		return control.Ceph{Error: fmt.Sprintf("a cluster with FSID %s answered", status.FSID)}
	}
	return control.Ceph{
		Health:           status.Health.Status,
		ManagerAvailable: status.MgrMap.Available,
		OSDs:             status.OSDMap.NumOSDs,
		OSDsUp:           status.OSDMap.NumUpOSDs,
		OSDsIn:           status.OSDMap.NumInOSDs,
	}
}

func entity(name string) string { return "client." + strings.TrimPrefix(name, "client.") }

// CreateClient creates an identity and keeps its handle for Connection.
func (c *Cluster) CreateClient(ctx context.Context, request control.ClientRequest) error {
	client, err := c.container.CreateClient(ctx, request.Name, ceph.ClientCaps{
		Mon: request.Mon, OSD: request.OSD, MGR: request.MGR, MDS: request.MDS,
	})
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clients[client.Name()] = client
	return nil
}

// Clients lists the identities that CreateClient created.
func (c *Cluster) Clients() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	names := make([]string, 0, len(c.clients))
	for name := range c.clients {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Connection returns the files of an identity from CreateClient. It fails when
// Ceph no longer holds the key, and never falls back to another identity.
func (c *Cluster) Connection(ctx context.Context, name string) (control.Connection, error) {
	c.mu.Lock()
	client := c.clients[entity(name)]
	c.mu.Unlock()
	if client == nil {
		return control.Connection{}, fmt.Errorf("%s was not created with this tool", entity(name))
	}
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	// ConnectionConfig is a copy from the creation. This read compares its key
	// with the one that Ceph holds now.
	if _, err := client.Capabilities(ctx); err != nil {
		return control.Connection{}, fmt.Errorf("verify the key of %s: %w", client.Name(), err)
	}
	files, err := client.ConnectionConfig()
	if err != nil {
		return control.Connection{}, err
	}
	return control.Connection{Entity: client.Name(), Conf: files.Conf, Keyring: files.Keyring, KeyringPath: client.KeyringPath()}, nil
}

// AdminConnection returns the files of client.admin.
func (c *Cluster) AdminConnection(ctx context.Context) (control.Connection, error) {
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	files, err := c.container.ConnectionConfig(ctx)
	if err != nil {
		return control.Connection{}, err
	}
	return control.Connection{Entity: "client.admin", Conf: files.Conf, Keyring: files.Keyring}, nil
}

// Consumers names the containers on the cluster network that the cluster does
// not own. They would keep the network from being removed.
func (c *Cluster) Consumers(ctx context.Context) ([]string, error) {
	if c.facts.Network.Name == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	return consumers(ctx, c.facts.Network.Name)
}

// Terminate removes the cluster. After an error, call it again to retry what
// is left.
func (c *Cluster) Terminate(ctx context.Context) error {
	return c.container.Terminate(ctx)
}

// ErrOtherEngine reports that the selected Docker engine is not the one that
// ran the cluster.
var ErrOtherEngine = errors.New("the selected Docker engine is not the one that ran the cluster")
