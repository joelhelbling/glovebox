package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// Compile-time check that DockerRuntime implements Runtime.
var _ Runtime = (*DockerRuntime)(nil)

// DockerRuntime implements Runtime using the Docker CLI.
type DockerRuntime struct {
	io Stdio
}

// NewDocker creates a Docker runtime with the given I/O streams.
func NewDocker(io Stdio) *DockerRuntime {
	return &DockerRuntime{io: io}
}

func (d *DockerRuntime) ID() string   { return "docker" }
func (d *DockerRuntime) Name() string { return "Docker" }

func (d *DockerRuntime) ImageExists(name string) bool {
	cmd := exec.Command("docker", "image", "inspect", name)
	return cmd.Run() == nil
}

func (d *DockerRuntime) GetImageDigest(name string) (string, error) {
	cmd := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", name)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if isDockerImageNotFound(msg) || isDockerImageNotFound(stdout.String()) {
			return "", fmt.Errorf("%w: %s", ErrImageNotFound, name)
		}
		if msg != "" {
			return "", fmt.Errorf("inspecting image %s: %w: %s", name, err, msg)
		}
		return "", fmt.Errorf("inspecting image %s: %w", name, err)
	}
	digest := strings.TrimSpace(stdout.String())
	if digest == "" {
		return "", fmt.Errorf("%w: %s", ErrImageNotFound, name)
	}
	return digest, nil
}

// isDockerImageNotFound reports whether the output of `docker image inspect` says the
// image itself is missing. Real Docker messages are
// "Error response from daemon: No such image: <name>" (image inspect) and
// "error: no such object: <name>" (generic inspect).
//
// A bare "not found" is deliberately not matched: it also appears in unrelated failures
// that would otherwise be turned into ErrImageNotFound, which callers interpret as
// "build the image".
func isDockerImageNotFound(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "no such image") ||
		strings.Contains(lower, "no such object")
}

// isDockerContainerNotFound reports whether the output of `docker container inspect` says
// the container itself is missing ("Error response from daemon: No such container: <name>"
// or "error: no such object: <name>"). A bare "not found" is not matched.
func isDockerContainerNotFound(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "no such container") ||
		strings.Contains(lower, "no such object")
}

func (d *DockerRuntime) BuildImage(dockerfilePath, contextDir, imageName string) error {
	cmd := exec.Command("docker", "build", "-t", imageName, "-f", dockerfilePath, contextDir)
	cmd.Stdout = d.io.Stdout
	cmd.Stderr = d.io.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker build failed: %w", err)
	}
	return nil
}

func (d *DockerRuntime) RemoveImage(name string) error {
	return exec.Command("docker", "rmi", name).Run()
}

func (d *DockerRuntime) ListImages(filterRef string) ([]string, error) {
	cmd := exec.Command("docker", "images", "--filter", fmt.Sprintf("reference=%s", filterRef), "--format", "{{.Repository}}:{{.Tag}}")
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var images []string
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if line != "" {
			images = append(images, line)
		}
	}
	return images, nil
}

func (d *DockerRuntime) ContainerExists(name string) bool {
	cmd := exec.Command("docker", "container", "inspect", name)
	return cmd.Run() == nil
}

func (d *DockerRuntime) ContainerRunning(name string) bool {
	cmd := exec.Command("docker", "container", "inspect", "-f", "{{.State.Running}}", name)
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(output)) == "true"
}

// buildRunArgs constructs the argument list for `docker run`.
func (d *DockerRuntime) buildRunArgs(cfg RunConfig) []string {
	args := []string{"run", "-it"}
	if cfg.Remove {
		args = append(args, "--rm")
	}
	args = append(args,
		"--name", cfg.ContainerName,
		"-v", fmt.Sprintf("%s:%s", cfg.HostPath, cfg.WorkspacePath),
		"-w", cfg.WorkspacePath,
	)

	if cfg.Hostname != "" {
		args = append(args, "--hostname", cfg.Hostname)
	}

	if len(cfg.Labels) > 0 {
		labelKeys := make([]string, 0, len(cfg.Labels))
		for k := range cfg.Labels {
			labelKeys = append(labelKeys, k)
		}
		sort.Strings(labelKeys)
		for _, key := range labelKeys {
			args = append(args, "--label", fmt.Sprintf("%s=%s", key, cfg.Labels[key]))
		}
	}

	keys := make([]string, 0, len(cfg.Env))
	for k := range cfg.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "-e", fmt.Sprintf("%s=%s", key, cfg.Env[key]))
	}

	args = append(args, cfg.ImageName)
	return args
}

func (d *DockerRuntime) RunInteractive(cfg RunConfig) error {
	args := d.buildRunArgs(cfg)
	cmd := exec.Command("docker", args...)
	cmd.Stdin = d.io.Stdin
	cmd.Stdout = d.io.Stdout
	cmd.Stderr = d.io.Stderr
	return d.normalizeExitError(cmd.Run())
}

func (d *DockerRuntime) StartInteractive(name string) error {
	cmd := exec.Command("docker", "start", "-ai", name)
	cmd.Stdin = d.io.Stdin
	cmd.Stdout = d.io.Stdout
	cmd.Stderr = d.io.Stderr
	return d.normalizeExitError(cmd.Run())
}

// buildAttachArgs constructs the argument list for `docker exec` when attaching to a running container.
func (d *DockerRuntime) buildAttachArgs(name, workspacePath, shell string) []string {
	args := []string{"exec", "-it"}
	if workspacePath != "" {
		args = append(args, "-w", workspacePath)
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	args = append(args, name, shell)
	return args
}

func (d *DockerRuntime) Attach(name, workspacePath, shell string) error {
	resolvedShell := resolveAttachShell(shell, func(s string) bool {
		return exec.Command("docker", "exec", name, "sh", "-c", `command -v "$1" >/dev/null 2>&1`, "--", s).Run() == nil
	})
	args := d.buildAttachArgs(name, workspacePath, resolvedShell)
	cmd := exec.Command("docker", args...)
	cmd.Stdin = d.io.Stdin
	cmd.Stdout = d.io.Stdout
	cmd.Stderr = d.io.Stderr
	return d.normalizeExitError(cmd.Run())
}

func (d *DockerRuntime) StopContainer(name string) error {
	cmd := exec.Command("docker", "container", "stop", name)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("stopping container %s: %w: %s", name, err, msg)
		}
		return fmt.Errorf("stopping container %s: %w", name, err)
	}
	return nil
}

func (d *DockerRuntime) RemoveContainer(name string) error {
	return exec.Command("docker", "container", "rm", name).Run()
}

func (d *DockerRuntime) ForceRemoveContainer(name string) error {
	return exec.Command("docker", "container", "rm", "-f", name).Run()
}

func (d *DockerRuntime) ListContainers(filterName string, all bool) ([]ContainerInfo, error) {
	args := []string{"container", "ls"}
	if all {
		args = append(args, "-a")
	}
	if filterName != "" {
		args = append(args, "--filter", fmt.Sprintf("name=%s", filterName))
	}
	args = append(args, "--format", "{{.Names}}\t{{.Image}}\t{{.State}}")

	cmd := exec.Command("docker", args...)
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	return parseContainerListOutput(string(output)), nil
}

func parseContainerListOutput(output string) []ContainerInfo {
	var containers []ContainerInfo
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 2 {
			continue
		}
		status := "stopped"
		if len(parts) >= 3 && strings.EqualFold(strings.TrimSpace(parts[2]), "running") {
			status = "running"
		}
		containers = append(containers, ContainerInfo{
			Name:   parts[0],
			Image:  parts[1],
			Status: status,
		})
	}
	return containers
}

func (d *DockerRuntime) InspectContainer(name string) (*ContainerState, error) {
	cmd := exec.Command("docker", "container", "inspect", name)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if isDockerContainerNotFound(msg) || isDockerContainerNotFound(stdout.String()) {
			return &ContainerState{Exists: false}, nil
		}
		if msg != "" {
			return nil, fmt.Errorf("inspecting container %s: %w: %s", name, err, msg)
		}
		return nil, fmt.Errorf("inspecting container %s: %w", name, err)
	}
	return parseDockerContainerInspect(stdout.Bytes())
}

func parseDockerContainerInspect(output []byte) (*ContainerState, error) {
	var containers []struct {
		Image string `json:"Image"`
		State struct {
			Running bool `json:"Running"`
		} `json:"State"`
		Config struct {
			Env    []string          `json:"Env"`
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(output, &containers); err != nil {
		return nil, fmt.Errorf("failed to parse container inspect output: %w", err)
	}
	if len(containers) == 0 {
		return &ContainerState{Exists: false}, nil
	}
	c := containers[0]
	labels := c.Config.Labels
	if labels == nil {
		labels = make(map[string]string)
	}
	return &ContainerState{
		Exists:      true,
		Running:     c.State.Running,
		ImageDigest: strings.TrimSpace(c.Image),
		Env:         parseEnvList(c.Config.Env),
		Labels:      labels,
	}, nil
}

func (d *DockerRuntime) Diff(name string) ([]FileDiff, error) {
	cmd := exec.Command("docker", "diff", name)
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	var diffs []FileDiff
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " ", 2)
		if len(parts) == 2 {
			diffs = append(diffs, FileDiff{ChangeType: parts[0], Path: parts[1]})
		}
	}
	return diffs, nil
}

func (d *DockerRuntime) Commit(containerName, imageName string) error {
	return exec.Command("docker", "commit", containerName, imageName).Run()
}

func (d *DockerRuntime) Capabilities() Capabilities {
	return Capabilities{
		SupportsDiff:   true,
		SupportsCommit: true,
		SupportsExport: true,
	}
}

// normalizeExitError filters out normal container exit codes while preserving
// Docker-specific errors that indicate real problems.
//
// Exit codes:
//   - 125: Docker daemon error (failed to create/start container)
//   - 126: Command cannot be invoked (permission denied)
//   - 127: Command not found in container
//   - 137: Container killed by SIGKILL (often OOM killer)
//   - Other: Normal exit (including non-zero from last shell command)
func (d *DockerRuntime) normalizeExitError(err error) error {
	if err == nil {
		return nil
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		return err
	}

	code := exitErr.ExitCode()
	switch {
	case code >= 125 && code <= 127:
		return fmt.Errorf("docker error (exit %d): %w", code, err)
	case code == 137:
		return fmt.Errorf("container was killed (exit 137, possibly out of memory)")
	default:
		return nil
	}
}
