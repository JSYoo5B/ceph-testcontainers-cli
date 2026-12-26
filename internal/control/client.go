package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
)

// ErrUnreachable reports that no controller answered on the socket.
var ErrUnreachable = errors.New("controller does not answer")

// Client talks to the controller of one cluster.
type Client struct {
	http http.Client
	id   string
}

// NewClient addresses the cluster with the given ID on a socket.
func NewClient(socket, id string) *Client {
	return &Client{id: id, http: http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", socket)
		},
	}}}
}

// Status describes the cluster. With live it also asks Ceph.
func (c *Client) Status(ctx context.Context, live bool) (Cluster, error) {
	path := "/status"
	if live {
		path += "?live=true"
	}
	var cluster Cluster
	return cluster, c.do(ctx, http.MethodGet, path, nil, &cluster)
}

// CreateClient creates a Cephx identity.
func (c *Client) CreateClient(ctx context.Context, request ClientRequest) error {
	return c.do(ctx, http.MethodPost, "/clients", request, nil)
}

// Connection returns the files of an identity created by CreateClient.
func (c *Client) Connection(ctx context.Context, name string) (Connection, error) {
	var connection Connection
	return connection, c.do(ctx, http.MethodGet, "/connection?client="+url.QueryEscape(name), nil, &connection)
}

// AdminConnection returns the files of client.admin.
func (c *Client) AdminConnection(ctx context.Context) (Connection, error) {
	var connection Connection
	return connection, c.do(ctx, http.MethodGet, "/connection/admin", nil, &connection)
}

// Down starts the removal and returns without waiting for it.
func (c *Client) Down(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/down", nil, nil)
}

func (c *Client) do(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://controller"+path, body)
	if err != nil {
		return err
	}
	request.Header.Set(ClusterIDHeader, c.id)
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%w: %w", ErrUnreachable, ctx.Err())
		}
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 {
		var reply errorReply
		if json.NewDecoder(response.Body).Decode(&reply) != nil || reply.Error == "" {
			return fmt.Errorf("controller refused the request: %s", response.Status)
		}
		return errors.New(reply.Error)
	}
	if output == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(output)
}
