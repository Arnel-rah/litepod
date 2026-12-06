package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/opencontainers/image-spec/specs-go/v1"
)

type fakeDocker struct {
	listOptions    container.ListOptions
	containers     []container.Summary
	listErr        error
	removed        []string
	removeErr      error
	createdConfig  *container.Config
	createResponse container.CreateResponse
	createErr      error
	startedID      string
	startErr       error
}

func (f *fakeDocker) ContainerList(_ context.Context, options container.ListOptions) ([]container.Summary, error) {
	f.listOptions = options
	return f.containers, f.listErr
}

func (f *fakeDocker) ContainerRemove(_ context.Context, id string, _ container.RemoveOptions) error {
	f.removed = append(f.removed, id)
	return f.removeErr
}

func (f *fakeDocker) ContainerCreate(_ context.Context, config *container.Config, _ *container.HostConfig, _ *network.NetworkingConfig, _ *v1.Platform, _ string) (container.CreateResponse, error) {
	f.createdConfig = config
	return f.createResponse, f.createErr
}

func (f *fakeDocker) ContainerStart(_ context.Context, id string, _ container.StartOptions) error {
	f.startedID = id
	return f.startErr
}

func TestStartPodScopesCleanupToProject(t *testing.T) {
	projectPath := t.TempDir()
	var output bytes.Buffer
	docker := &fakeDocker{
		containers:     []container.Summary{{ID: "existing-container-id"}},
		createResponse: container.CreateResponse{ID: "new-container-id"},
	}

	if err := startPod(context.Background(), docker, projectPath, "test-password", &output); err != nil {
		t.Fatalf("startPod() error = %v", err)
	}

	filters := docker.listOptions.Filters.Get("label")
	if len(filters) != 2 ||
		!slices.Contains(filters, "app=litepod") ||
		!slices.Contains(filters, "litepod.project-path="+projectPath) {
		t.Fatalf("container list label filters = %v", filters)
	}
	if len(docker.removed) != 1 || docker.removed[0] != "existing-container-id" {
		t.Fatalf("removed containers = %v", docker.removed)
	}
	if docker.createdConfig.Labels["litepod.project-path"] != projectPath {
		t.Fatalf("created container project label = %q", docker.createdConfig.Labels["litepod.project-path"])
	}
	if docker.startedID != "new-container-id" {
		t.Fatalf("started container ID = %q", docker.startedID)
	}
	if bytes.Contains(output.Bytes(), []byte("test-password")) {
		t.Fatal("startup output exposed the configured password")
	}
	if !slices.Contains(docker.createdConfig.Env, "PASSWORD=test-password") {
		t.Fatalf("container environment does not contain the configured password")
	}
}

func TestPasswordFromEnvironmentRequiresConfiguredPassword(t *testing.T) {
	t.Setenv("LITEPOD_PASSWORD", "")

	if _, err := passwordFromEnvironment(); err == nil {
		t.Fatal("passwordFromEnvironment() succeeded without a password")
	}
}

func TestPasswordFromEnvironmentUsesConfiguredPassword(t *testing.T) {
	t.Setenv("LITEPOD_PASSWORD", "configured-password")

	password, err := passwordFromEnvironment()
	if err != nil {
		t.Fatalf("passwordFromEnvironment() error = %v", err)
	}
	if password != "configured-password" {
		t.Fatalf("passwordFromEnvironment() = %q, want configured password", password)
	}
}

func TestStartPodReturnsContainerListError(t *testing.T) {
	listErr := errors.New("Docker unavailable")
	docker := &fakeDocker{listErr: listErr}

	err := startPod(context.Background(), docker, t.TempDir(), "test-password", &bytes.Buffer{})
	if !errors.Is(err, listErr) {
		t.Fatalf("startPod() error = %v, want wrapped %v", err, listErr)
	}
	if docker.createdConfig != nil {
		t.Fatal("container was created after listing failed")
	}
}

func TestStartPodReturnsContainerRemovalError(t *testing.T) {
	removeErr := errors.New("remove failed")
	docker := &fakeDocker{
		containers: []container.Summary{{ID: "existing-container-id"}},
		removeErr:  removeErr,
	}

	err := startPod(context.Background(), docker, t.TempDir(), "test-password", &bytes.Buffer{})
	if !errors.Is(err, removeErr) {
		t.Fatalf("startPod() error = %v, want wrapped %v", err, removeErr)
	}
	if docker.createdConfig != nil {
		t.Fatal("container was created after removal failed")
	}
}

func TestResolveProjectPathRequiresDirectory(t *testing.T) {
	filePath := filepath.Join(t.TempDir(), "project.txt")
	if err := os.WriteFile(filePath, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := resolveProjectPath([]string{filePath}); err == nil {
		t.Fatal("resolveProjectPath() succeeded for a file")
	}
}
