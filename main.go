package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/go-connections/nat"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

type dockerAPI interface {
	ContainerList(context.Context, container.ListOptions) ([]container.Summary, error)
	ContainerRemove(context.Context, string, container.RemoveOptions) error
	ContainerCreate(context.Context, *container.Config, *container.HostConfig, *network.NetworkingConfig, *ocispec.Platform, string) (container.CreateResponse, error)
	ContainerStart(context.Context, string, container.StartOptions) error
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "litepod: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) (err error) {
	projectPath, err := resolveProjectPath(args)
	if err != nil {
		return err
	}

	password, err := passwordFromEnvironment()
	if err != nil {
		return err
	}

	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return fmt.Errorf("create Docker client: %w", err)
	}
	defer func() {
		if closeErr := cli.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close Docker client: %w", closeErr))
		}
	}()

	return startPod(ctx, cli, projectPath, password, os.Stdout)
}

func passwordFromEnvironment() (string, error) {
	password := os.Getenv("LITEPOD_PASSWORD")
	if password == "" {
		return "", fmt.Errorf("LITEPOD_PASSWORD must be set to start a pod")
	}
	return password, nil
}

func resolveProjectPath(args []string) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("usage: litepod <path_to_project>")
	}

	projectPath, err := filepath.Abs(args[0])
	if err != nil {
		return "", fmt.Errorf("resolve project path: %w", err)
	}
	projectPath, err = filepath.EvalSymlinks(projectPath)
	if err != nil {
		return "", fmt.Errorf("resolve project path %q: %w", projectPath, err)
	}

	info, err := os.Stat(projectPath)
	if err != nil {
		return "", fmt.Errorf("inspect project path %q: %w", projectPath, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project path %q is not a directory", projectPath)
	}

	return projectPath, nil
}

func startPod(ctx context.Context, cli dockerAPI, projectPath, password string, output io.Writer) error {
	if _, err := fmt.Fprintf(output, "Litepod Cloud-Ready starting for: %s\n", projectPath); err != nil {
		return fmt.Errorf("write startup message: %w", err)
	}

	f := filters.NewArgs()
	f.Add("label", "app=litepod")
	f.Add("label", "litepod.project-path="+projectPath)
	containers, err := cli.ContainerList(ctx, container.ListOptions{All: true, Filters: f})
	if err != nil {
		return fmt.Errorf("list existing project containers: %w", err)
	}

	for _, c := range containers {
		shortID := c.ID
		if len(shortID) > 10 {
			shortID = shortID[:10]
		}
		if _, err := fmt.Fprintf(output, "Cleaning up old container %s...\n", shortID); err != nil {
			return fmt.Errorf("write cleanup message: %w", err)
		}
		if err := cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true}); err != nil {
			return fmt.Errorf("remove old container %q: %w", c.ID, err)
		}
	}

	containerPort, err := nat.NewPort("tcp", "8080")
	if err != nil {
		return fmt.Errorf("create container port: %w", err)
	}
	portMap := nat.PortMap{
		containerPort: {{HostIP: "0.0.0.0", HostPort: "8080"}},
	}

	resp, err := cli.ContainerCreate(ctx, &container.Config{
		Image: "litepod-node",
		Env:   []string{"PASSWORD=" + password},
		Labels: map[string]string{
			"app":                  "litepod",
			"litepod.project-path": projectPath,
		},
		WorkingDir:   "/home/coder/project",
		ExposedPorts: nat.PortSet{containerPort: struct{}{}},
	}, &container.HostConfig{
		PortBindings: portMap,
		Binds: []string{
			projectPath + ":/home/coder/project",
		},
	}, nil, nil, "")
	if err != nil {
		return fmt.Errorf("create project container: %w", err)
	}

	if err := cli.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		return fmt.Errorf("start project container %q: %w", resp.ID, err)
	}

	if _, err := fmt.Fprintln(output, "Remote IDE started!"); err != nil {
		return fmt.Errorf("write startup result: %w", err)
	}
	if _, err := fmt.Fprintln(output, "Access it at http://localhost:8080 (or via your Ngrok URL)"); err != nil {
		return fmt.Errorf("write access message: %w", err)
	}
	return nil
}
