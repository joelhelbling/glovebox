// Package runtime abstracts container runtimes (Docker, Apple Containers, etc.)
package runtime

import (
	"errors"
	"io"
	"strings"
)

// ErrNotSupported is returned when an operation is not supported by the runtime.
var ErrNotSupported = errors.New("operation not supported by this runtime")

// ErrUnknownRuntime is returned when an unrecognized runtime override is specified.
var ErrUnknownRuntime = errors.New("unknown runtime")

// ErrImageNotFound is returned by GetImageDigest when the requested image does not exist.
var ErrImageNotFound = errors.New("image not found")

// PassthroughEnvLabel is the container label storing the comma-separated sorted list of
// passthrough_env variable names injected at container creation time.
const PassthroughEnvLabel = "glovebox.passthrough_env"

// Runtime abstracts a container runtime.
type Runtime interface {
	// ID returns the canonical lowercase runtime identifier (e.g., "docker", "apple").
	ID() string
	// Name returns the human-readable runtime name (e.g., "Docker", "Apple Containers").
	Name() string

	// Image operations
	ImageExists(name string) bool
	GetImageDigest(name string) (string, error)
	BuildImage(dockerfilePath, contextDir, imageName string) error
	RemoveImage(name string) error
	ListImages(filterRef string) ([]string, error)

	// Container lifecycle
	ContainerExists(name string) bool
	ContainerRunning(name string) bool
	RunInteractive(cfg RunConfig) error
	StartInteractive(name string) error
	Attach(name, workspacePath, shell string) error
	StopContainer(name string) error
	RemoveContainer(name string) error
	ForceRemoveContainer(name string) error
	ListContainers(filterName string, all bool) ([]ContainerInfo, error)

	// Container state inspection
	InspectContainer(name string) (*ContainerState, error)
	Diff(name string) ([]FileDiff, error)
	Commit(containerName, imageName string) error

	// Capabilities reports which optional features this runtime supports.
	Capabilities() Capabilities
}

// ContainerState holds runtime state and metadata returned by InspectContainer.
type ContainerState struct {
	Exists      bool
	Running     bool
	ImageDigest string
	Env         map[string]string
	Labels      map[string]string
}

// RunConfig holds the parameters for creating and running a new container.
type RunConfig struct {
	ContainerName string
	ImageName     string
	HostPath      string
	WorkspacePath string
	Env           map[string]string // Pre-resolved key=value pairs
	Labels        map[string]string // Key=value container labels (--label)
	Hostname      string            // Docker: --hostname flag. Apple Containers: ignored (--name sets hostname).
	Remove        bool              // Pass --rm so the runtime removes the container on exit
}

// ContainerInfo represents a container returned by list operations.
type ContainerInfo struct {
	Name   string
	Image  string
	Status string // "running" or "stopped"
}

// FileDiff represents a single filesystem change in a container.
type FileDiff struct {
	ChangeType string // "A" (added), "C" (changed), "D" (deleted)
	Path       string
}

// Capabilities describes which optional features a runtime supports.
type Capabilities struct {
	SupportsDiff   bool
	SupportsCommit bool
	SupportsExport bool
}

// Stdio holds the I/O streams for interactive container operations.
type Stdio struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// parseEnvList converts a slice of "KEY=VALUE" entries into a map.
// Entries without '=' are skipped.
func parseEnvList(entries []string) map[string]string {
	env := make(map[string]string, len(entries))
	for _, entry := range entries {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || k == "" {
			continue
		}
		env[k] = v
	}
	return env
}

// resolveAttachShell selects the shell to use when attaching to a running container.
// If shell is empty or "/bin/sh", it returns "/bin/sh" without invoking exists.
// Otherwise, if exists is provided and reports that shell is not available, it falls back to "/bin/sh".
func resolveAttachShell(shell string, exists func(string) bool) string {
	if shell == "" || shell == "/bin/sh" {
		return "/bin/sh"
	}
	if exists != nil && !exists(shell) {
		return "/bin/sh"
	}
	return shell
}
