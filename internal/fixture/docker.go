package fixture

import (
	"context"
	"fmt"
	"slices"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
)

const sessionLabel = "org.testcontainers.sessionId"

// SessionID labels every Docker resource that this process creates. It derives
// from the parent process.
func SessionID() string { return testcontainers.SessionID() }

func withDocker[T any](ctx context.Context, use func(*testcontainers.DockerClient) (T, error)) (T, error) {
	docker, err := testcontainers.NewDockerClientWithOpts(ctx)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("connect to Docker: %w", err)
	}
	defer docker.Close()
	return use(docker)
}

// EngineID identifies the selected Docker engine.
func EngineID(ctx context.Context) (string, error) {
	return withDocker(ctx, func(docker *testcontainers.DockerClient) (string, error) {
		info, err := docker.Info(ctx, client.InfoOptions{})
		return info.Info.ID, err
	})
}

// Leftovers lists the containers, networks and volumes of a session,
// including the Ryuk container while it is still cleaning up.
func Leftovers(ctx context.Context, engineID, sessionID string) ([]string, error) {
	return withDocker(ctx, func(docker *testcontainers.DockerClient) ([]string, error) {
		info, err := docker.Info(ctx, client.InfoOptions{})
		if err != nil {
			return nil, err
		}
		if info.Info.ID != engineID {
			return nil, ErrOtherEngine
		}
		filters := make(client.Filters).Add("label", sessionLabel+"="+sessionID)
		containers, err := docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
		if err != nil {
			return nil, err
		}
		networks, err := docker.NetworkList(ctx, client.NetworkListOptions{Filters: filters})
		if err != nil {
			return nil, err
		}
		volumes, err := docker.VolumeList(ctx, client.VolumeListOptions{Filters: filters})
		if err != nil {
			return nil, err
		}
		var left []string
		for _, item := range containers.Items {
			left = append(left, "container "+item.ID)
		}
		for _, item := range networks.Items {
			left = append(left, "network "+item.Name)
		}
		for _, item := range volumes.Items {
			left = append(left, "volume "+item.Name)
		}
		return left, nil
	})
}

func consumers(ctx context.Context, network string) ([]string, error) {
	return withDocker(ctx, func(docker *testcontainers.DockerClient) ([]string, error) {
		inspected, err := docker.NetworkInspect(ctx, network, client.NetworkInspectOptions{})
		if err != nil {
			return nil, err
		}
		filters := make(client.Filters).Add("label", sessionLabel+"="+SessionID())
		owned, err := docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
		if err != nil {
			return nil, err
		}
		ids := map[string]bool{}
		for _, item := range owned.Items {
			ids[item.ID] = true
		}
		var names []string
		for id, endpoint := range inspected.Network.Containers {
			if !ids[id] {
				names = append(names, endpoint.Name)
			}
		}
		slices.Sort(names)
		return names, nil
	})
}
