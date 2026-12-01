package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// Compile-time checks that AppleRuntime implements Runtime and the optional EnvValidator.
var (
	_ Runtime      = (*AppleRuntime)(nil)
	_ EnvValidator = (*AppleRuntime)(nil)
)

// AppleRuntime implements Runtime using Apple Containers (macOS).
type AppleRuntime struct {
	io Stdio
}

// NewApple creates an Apple Containers runtime with the given I/O streams.
func NewApple(io Stdio) *AppleRuntime {
	return &AppleRuntime{io: io}
}

func (a *AppleRuntime) ID() string   { return "apple" }
func (a *AppleRuntime) Name() string { return "Apple Containers" }

func (a *AppleRuntime) ImageExists(name string) bool {
	cmd := exec.Command("container", "image", "inspect", name)
	return cmd.Run() == nil
}

func (a *AppleRuntime) GetImageDigest(name string) (string, error) {
	cmd := exec.Command("container", "image", "inspect", name)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if isAppleImageNotFound(msg) || isAppleImageNotFound(stdout.String()) {
			return "", fmt.Errorf("%w: %s", ErrImageNotFound, name)
		}
		if msg != "" {
			return "", fmt.Errorf("inspecting image %s: %w: %s", name, err, msg)
		}
		return "", fmt.Errorf("inspecting image %s: %w", name, err)
	}
	return parseImageDigest(stdout.Bytes(), name)
}

// isAppleImageNotFound reports whether the output of `container image inspect` says the
// image itself is missing. Apple container CLI (1.7.1) fails with
// "Error: image not found: <name>".
//
// Only that phrase is matched. Broader matches such as a bare "not found" would turn
// unrelated failures (missing binary, missing volume/network, DNS lookup failures) into
// ErrImageNotFound, which callers interpret as "build the image".
func isAppleImageNotFound(output string) bool {
	return strings.Contains(strings.ToLower(output), "image not found")
}

// isAppleContainerNotFound reports whether the output of `container inspect` says the
// container itself is missing. Apple container CLI (1.7.1) fails with
// "Error: container not found: <name>".
//
// Only that phrase is matched. Broader matches such as a bare "not found" would turn
// unrelated failures into "the container does not exist", which callers interpret as
// "create the container".
func isAppleContainerNotFound(output string) bool {
	return strings.Contains(strings.ToLower(output), "container not found")
}

// parseImageDigest extracts the image digest from `container image inspect` JSON output.
// Supports container CLI 1.x (configuration.descriptor.digest), legacy pre-1.0 (index.digest),
// and id fallback (normalized with "sha256:" prefix if absent).
func parseImageDigest(output []byte, name string) (string, error) {
	var images []struct {
		Configuration struct {
			Descriptor struct {
				Digest string `json:"digest"`
			} `json:"descriptor"`
		} `json:"configuration"`
		Index struct {
			Digest string `json:"digest"`
		} `json:"index"`
		ID string `json:"id"`
	}
	if err := json.Unmarshal(output, &images); err != nil {
		return "", fmt.Errorf("failed to parse image inspect output: %w", err)
	}
	if len(images) == 0 {
		return "", fmt.Errorf("%w: %s", ErrImageNotFound, name)
	}
	if d := strings.TrimSpace(images[0].Configuration.Descriptor.Digest); d != "" {
		return d, nil
	}
	if d := strings.TrimSpace(images[0].Index.Digest); d != "" {
		return d, nil
	}
	if id := strings.TrimSpace(images[0].ID); id != "" {
		if !strings.Contains(id, ":") {
			return "sha256:" + id, nil
		}
		return id, nil
	}
	return "", fmt.Errorf("no digest found in image inspect output for %q", name)
}

func (a *AppleRuntime) BuildImage(dockerfilePath, contextDir, imageName string) error {
	// Ensure builder is running before building
	if err := a.ensureBuilder(); err != nil {
		return fmt.Errorf("failed to start builder: %w", err)
	}

	cmd := exec.Command("container", "build", "-t", imageName, "-f", dockerfilePath, contextDir)
	cmd.Stdout = a.io.buildOutput()
	cmd.Stderr = a.io.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("container build failed: %w", err)
	}
	return nil
}

func (a *AppleRuntime) RemoveImage(name string) error {
	return exec.Command("container", "image", "rm", name).Run()
}

// appleImageEntry represents a single entry from `container image ls --format json`.
// Supports both Apple Containers CLI 1.x (configuration.name) and legacy pre-1.0 (reference).
type appleImageEntry struct {
	Reference     string `json:"reference"`
	Configuration struct {
		Name string `json:"name"`
	} `json:"configuration"`
}

func (a *AppleRuntime) ListImages(filterRef string) ([]string, error) {
	cmd := exec.Command("container", "image", "ls", "--format", "json")
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	return parseImageListJSON(output, filterRef)
}

func parseImageListJSON(output []byte, filterRef string) ([]string, error) {
	var allImages []appleImageEntry
	if err := json.Unmarshal(output, &allImages); err != nil {
		return nil, fmt.Errorf("failed to parse image list: %w", err)
	}

	var images []string
	for _, img := range allImages {
		ref := img.Configuration.Name
		if ref == "" {
			ref = img.Reference
		}
		if ref == "" {
			continue
		}
		// Strip "docker.io/library/" prefix for matching against short names
		name := stripDockerHubPrefix(ref)
		if matchesFilter(name, filterRef) {
			images = append(images, name)
		}
	}
	return images, nil
}

func (a *AppleRuntime) ContainerExists(name string) bool {
	cmd := exec.Command("container", "inspect", name)
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	// Apple Containers returns [] (empty array) with exit 0 for non-existent containers.
	var results []json.RawMessage
	if err := json.Unmarshal(output, &results); err != nil {
		return false
	}
	return len(results) > 0
}

func (a *AppleRuntime) ContainerRunning(name string) bool {
	cmd := exec.Command("container", "inspect", name)
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	return parseContainerRunning(output)
}

// parseContainerRunning parses `container inspect` JSON output and reports whether
// the container is running. Supports both object status ({"status": {"state": "running"}})
// and legacy string status ({"status": "running"}).
func parseContainerRunning(output []byte) bool {
	var containers []struct {
		Status json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal(output, &containers); err != nil || len(containers) == 0 {
		return false
	}
	return parseContainerStatus(containers[0].Status)
}

func parseContainerStatus(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}

	var statusObj struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &statusObj); err == nil {
		return statusObj.State == "running"
	}

	var statusStr string
	if err := json.Unmarshal(raw, &statusStr); err == nil {
		return statusStr == "running"
	}

	return false
}

func (a *AppleRuntime) InspectContainer(name string) (*ContainerState, error) {
	cmd := exec.Command("container", "inspect", name)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if isAppleContainerNotFound(msg) || isAppleContainerNotFound(stdout.String()) {
			return &ContainerState{Exists: false}, nil
		}
		if msg != "" {
			return nil, fmt.Errorf("inspecting container %s: %w: %s", name, err, msg)
		}
		return nil, fmt.Errorf("inspecting container %s: %w", name, err)
	}
	return parseAppleContainerInspect(stdout.Bytes())
}

func parseAppleContainerInspect(output []byte) (*ContainerState, error) {
	var containers []struct {
		Status        json.RawMessage `json:"status"`
		Configuration struct {
			Image struct {
				Descriptor struct {
					Digest string `json:"digest"`
				} `json:"descriptor"`
			} `json:"image"`
			InitProcess struct {
				Environment []string `json:"environment"`
			} `json:"initProcess"`
			Labels map[string]string `json:"labels"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(output, &containers); err != nil {
		return nil, fmt.Errorf("failed to parse container inspect output: %w", err)
	}
	if len(containers) == 0 {
		return &ContainerState{Exists: false}, nil
	}
	c := containers[0]
	labels := c.Configuration.Labels
	if labels == nil {
		labels = make(map[string]string)
	}
	return &ContainerState{
		Exists:      true,
		Running:     parseContainerStatus(c.Status),
		ImageDigest: strings.TrimSpace(c.Configuration.Image.Descriptor.Digest),
		Env:         parseEnvList(c.Configuration.InitProcess.Environment),
		Labels:      labels,
	}, nil
}

// buildRunArgs constructs the argument list for `container run`.
//
// A plain interactive run always asks for a pseudo-TTY, exactly as it did before one-shot
// commands existed. Only runs carrying a command are terminal-aware: `container run` refuses -t
// when its own stdin is not a terminal, and a pseudo-TTY rewrites line endings in piped output.
func (a *AppleRuntime) buildRunArgs(cfg RunConfig) []string {
	flags := "-it"
	if len(cfg.Command) > 0 {
		flags = ttyFlag(TTYRequested(a.io))
	}
	return appleRunArgs(flags, cfg)
}

func appleRunArgs(ttyFlag string, cfg RunConfig) []string {
	args := []string{"run", ttyFlag}
	if cfg.Remove {
		args = append(args, "--rm")
	}
	args = append(args,
		"--name", cfg.ContainerName,
		"-v", fmt.Sprintf("%s:%s", cfg.HostPath, cfg.WorkspacePath),
		"-w", cfg.WorkspacePath,
	)
	args = appendRunMountArgs(args, cfg.Mounts)
	// Apple Containers has no --hostname flag; --name implicitly sets hostname.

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

	// Pass PublicEnv via `-e KEY=VALUE`, host-inherited PassthroughEnv via name-only
	// `-e NAME` (Apple's Parser.env(envList:) inherits name-only entries from the host
	// client environment), and env-file/-e values via `--env-file /dev/fd/3` (pipe on
	// cmd.ExtraFiles[0]). Apple's `Parser.envFile(path:)` in
	// Sources/Services/ContainerAPIService/Client/Parser.swift uses
	// FileHandle(forReadingFrom:) specifically to support named pipes and process
	// substitution (verified from apple/container 0.9.0 through 1.7.1), keeping secret
	// values off disk, out of argv, and out of the host `container` CLI's environment.
	args = appendRunEnvArgs(args, cfg)

	args = append(args, cfg.ImageName)
	args = append(args, cfg.Command...)
	return args
}

// CreateDetached is not supported: `container run` always creates and starts the container in
// one step, and Apple Containers detaches with the init process's stdio closed, which makes a
// shell-init container exit immediately.
func (a *AppleRuntime) CreateDetached(cfg RunConfig) error {
	return fmt.Errorf("%w: %s cannot create a container without running it", ErrNotSupported, "Apple Containers")
}

// buildExecArgs constructs the argument list for `container exec` running a one-shot command.
// The argv is appended after the container id: `container exec` captures everything after the
// container id verbatim (including options that belong to the command), so no `--` terminator is
// needed - Apple's CLI passes a literal `--` through as an argument.
func (a *AppleRuntime) buildExecArgs(name, workspacePath string, argv []string) []string {
	return appleExecArgs(ttyFlag(TTYRequested(a.io)), name, workspacePath, argv)
}

func appleExecArgs(ttyFlag, name, workspacePath string, argv []string) []string {
	args := []string{"exec", ttyFlag}
	if workspacePath != "" {
		args = append(args, "-w", workspacePath)
	}
	args = append(args, name)
	return append(args, argv...)
}

// ExecCommand runs argv once inside a running container. Apple Containers cannot keep a stopped
// container alive: `container start` without -a/-i detaches with the init process's stdin closed,
// so the container's shell exits before anything can exec into it. Commands in a stopped
// container are therefore reported as unsupported; a container created for the command (via
// RunInteractive with RunConfig.Command) works instead.
//
// Unlike Docker, this never starts a container on the command's behalf, so there is no container
// to clean up if Glovebox is interrupted: the `container exec` child shares Glovebox's process
// group and receives the signal directly.
func (a *AppleRuntime) ExecCommand(name, workspacePath string, argv []string) error {
	if !a.ContainerRunning(name) {
		return fmt.Errorf("%w: %s must have an attached session to stay running, so %q cannot be run in the stopped container %s", ErrContainerNotRunnable, "Apple Containers", strings.Join(argv, " "), name)
	}

	cmd := exec.Command("container", a.buildExecArgs(name, workspacePath, argv)...)
	cmd.Stdin = a.io.Stdin
	cmd.Stdout = a.io.Stdout
	cmd.Stderr = a.io.Stderr
	// `container exec` exits with the command's status, so every non-zero code - 125 included -
	// is the command's own status here.
	return execExitError(cmd.Run(), argv)
}

// ValidateEnvValues reports the first value in env that `container run --env-file` could not
// carry, naming variables only. It runs the same rules RunInteractive's formatEnvFile call
// enforces - including the rejection of Unicode newlines beyond \r and \n, which Apple
// Containers' parser splits lines on - so a caller can learn about an undeliverable value before
// it has removed or recreated a container.
func (a *AppleRuntime) ValidateEnvValues(env map[string]string) error {
	return validateEnvFile(env, envFileOptions{rejectUnicodeNewlines: true})
}

func (a *AppleRuntime) RunInteractive(cfg RunConfig) error {
	envPayload, err := formatEnvFile(cfg.Env, envFileOptions{rejectUnicodeNewlines: true})
	if err != nil {
		return err
	}

	args := a.buildRunArgs(cfg)
	cmd := exec.Command("container", args...)
	cmd.Stdin = a.io.Stdin
	cmd.Stdout = a.io.Stdout
	cmd.Stderr = a.io.Stderr

	err = runWithEnvPipe(cmd, envPayload)
	if len(cfg.Command) > 0 {
		// A one-shot command: `container run` exits with the command's status, and its own
		// diagnostics have already been streamed to the user.
		return runCLIExitError(err, cfg.Command)
	}
	return a.normalizeExitError(err)
}

func (a *AppleRuntime) StartInteractive(name string) error {
	cmd := exec.Command("container", "start", "-a", "-i", name)
	cmd.Stdin = a.io.Stdin
	cmd.Stdout = a.io.Stdout
	cmd.Stderr = a.io.Stderr
	return a.normalizeExitError(cmd.Run())
}

// buildAttachArgs constructs the argument list for `container exec` when attaching to a running container.
func (a *AppleRuntime) buildAttachArgs(name, workspacePath, shell string) []string {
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

// Attach connects to a running container. Apple Containers has no `attach`
// command, so we use `container exec -it [-w <workspacePath>] <name> <shell>` instead.
func (a *AppleRuntime) Attach(name, workspacePath, shell string) error {
	resolvedShell := resolveAttachShell(shell, func(s string) bool {
		return exec.Command("container", "exec", name, "sh", "-c", `command -v "$1" >/dev/null 2>&1`, "--", s).Run() == nil
	})
	args := a.buildAttachArgs(name, workspacePath, resolvedShell)
	cmd := exec.Command("container", args...)
	cmd.Stdin = a.io.Stdin
	cmd.Stdout = a.io.Stdout
	cmd.Stderr = a.io.Stderr
	return a.normalizeExitError(cmd.Run())
}

func (a *AppleRuntime) StopContainer(name string) error {
	cmd := exec.Command("container", "stop", name)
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

func (a *AppleRuntime) RemoveContainer(name string) error {
	return exec.Command("container", "rm", name).Run()
}

func (a *AppleRuntime) ForceRemoveContainer(name string) error {
	return exec.Command("container", "rm", "-f", name).Run()
}

// appleContainerEntry represents a single entry from `container ls --format json`.
type appleContainerEntry struct {
	Status        json.RawMessage `json:"status"`
	Configuration struct {
		ID    string `json:"id"`
		Image struct {
			Reference string `json:"reference"`
		} `json:"image"`
	} `json:"configuration"`
}

func (a *AppleRuntime) ListContainers(filterName string, all bool) ([]ContainerInfo, error) {
	args := []string{"ls", "--format", "json"}
	if all {
		args = append(args, "-a")
	}

	cmd := exec.Command("container", args...)
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	return parseContainerListJSON(output, filterName, all)
}

func parseContainerListJSON(output []byte, filterName string, all bool) ([]ContainerInfo, error) {
	var allContainers []appleContainerEntry
	if err := json.Unmarshal(output, &allContainers); err != nil {
		return nil, fmt.Errorf("failed to parse container list: %w", err)
	}

	var containers []ContainerInfo
	for _, c := range allContainers {
		name := c.Configuration.ID
		image := stripDockerHubPrefix(c.Configuration.Image.Reference)
		status := "stopped"
		if parseContainerStatus(c.Status) {
			status = "running"
		}
		if !all && status != "running" {
			continue
		}
		if filterName == "" || strings.Contains(name, filterName) {
			containers = append(containers, ContainerInfo{
				Name:   name,
				Image:  image,
				Status: status,
			})
		}
	}
	return containers, nil
}

func (a *AppleRuntime) Diff(name string) ([]FileDiff, error) {
	return nil, ErrNotSupported
}

func (a *AppleRuntime) Commit(containerName, imageName string) error {
	return ErrNotSupported
}

func (a *AppleRuntime) Capabilities() Capabilities {
	return Capabilities{
		SupportsDiff:   false,
		SupportsCommit: false,
		SupportsExport: true,
	}
}

// ensureBuilder starts the Apple Containers builder if it's not already running.
func (a *AppleRuntime) ensureBuilder() error {
	// Check if builder is already running
	if exec.Command("container", "builder", "info").Run() == nil {
		return nil
	}
	// Start the builder
	return exec.Command("container", "builder", "start").Run()
}

// normalizeExitError filters out normal container exit codes.
// Apple Containers uses similar conventions to Docker for exit codes.
func (a *AppleRuntime) normalizeExitError(err error) error {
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
		return fmt.Errorf("container runtime error (exit %d): %w", code, err)
	case code == 137:
		return fmt.Errorf("container was killed (exit 137, possibly out of memory)")
	default:
		return nil
	}
}

// stripDockerHubPrefix removes the "docker.io/library/" prefix that Apple Containers
// adds to locally-built images, so names match the short form used by glovebox.
func stripDockerHubPrefix(ref string) string {
	ref = strings.TrimPrefix(ref, "docker.io/library/")
	return ref
}

// matchesFilter checks if an image name matches a Docker-style reference filter.
// Supports simple prefix/glob matching (e.g., "glovebox*" matches "glovebox:base").
func matchesFilter(name, filter string) bool {
	if filter == "" {
		return true
	}
	// Handle glob-style filter (e.g., "glovebox*")
	if strings.HasSuffix(filter, "*") {
		prefix := strings.TrimSuffix(filter, "*")
		return strings.HasPrefix(name, prefix)
	}
	// Exact match or name-only match
	return name == filter || strings.HasPrefix(name, filter+":")
}
