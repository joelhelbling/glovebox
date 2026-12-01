package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
)

// Compile-time checks that DockerRuntime implements Runtime and the optional EnvValidator.
var (
	_ Runtime      = (*DockerRuntime)(nil)
	_ EnvValidator = (*DockerRuntime)(nil)
)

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
	cmd.Stdout = d.io.buildOutput()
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
//
// A plain interactive run always asks for a pseudo-TTY, exactly as it did before one-shot
// commands existed. Only runs carrying a command are terminal-aware: `docker run` refuses -t when
// its own stdin is not a terminal, and a pseudo-TTY rewrites line endings in piped output.
func (d *DockerRuntime) buildRunArgs(cfg RunConfig) []string {
	flags := "-it"
	if len(cfg.Command) > 0 {
		flags = ttyFlag(TTYRequested(d.io))
	}
	return dockerRunArgs(flags, cfg)
}

// ttyFlag returns the flag pair that asks the container CLI for stdin and, when Glovebox is
// attached to a terminal, a pseudo-TTY as well.
func ttyFlag(tty bool) string {
	if tty {
		return "-it"
	}
	return "-i"
}

func dockerRunArgs(ttyFlag string, cfg RunConfig) []string {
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

	// Pass PublicEnv via `-e KEY=VALUE`, host-inherited PassthroughEnv via name-only
	// `-e NAME` (Docker inherits name-only entries from the unmodified host environment,
	// preserving multi-line and arbitrary-size host values), and env-file/-e values via
	// `--env-file /dev/fd/3` backed by a pipe on cmd.ExtraFiles[0] (verified against
	// `docker run --help`, `docker create --help`, and live Docker 29.10.1).
	args = appendRunEnvArgs(args, cfg)

	args = append(args, cfg.ImageName)
	args = append(args, cfg.Command...)
	return args
}

// CreateDetached creates the container with `docker create` without starting it, so a one-shot
// command can be run inside it with ExecCommand while the container keeps the image's default
// init process.
//
// A pseudo-TTY is always recorded, even when Glovebox is not attached to a terminal: Docker
// keeps the master side of a TTY-enabled container open while it runs detached, which is what
// keeps the container's shell init process alive long enough to `docker exec` into it.
//
// No interrupt guard is armed here because nothing is started here. An interrupt landing during
// `docker create` leaves at most a container that was created and never started, and that is left
// in place on purpose: there is no running process to tear down, and a later `glovebox run` (or
// the ExecCommand this call is paired with) reuses the container. The start of that container is
// guarded where it happens, in ExecCommand.
func (d *DockerRuntime) CreateDetached(cfg RunConfig) error {
	envPayload, err := formatEnvFile(cfg.Env, envFileOptions{})
	if err != nil {
		return err
	}

	// The container is created to be exec'd into later: it keeps the image's default init process
	// and is never auto-removed.
	cfg.Command = nil
	cfg.Remove = false
	args := dockerRunArgs("-it", cfg)
	args[0] = "create"

	cmd := exec.Command("docker", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := runWithEnvPipe(cmd, envPayload); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("creating container %s: %w: %s", cfg.ContainerName, err, msg)
		}
		return fmt.Errorf("creating container %s: %w", cfg.ContainerName, err)
	}
	return nil
}

// buildExecArgs constructs the argument list for `docker exec` running a one-shot command.
// The argv is appended verbatim after the container name: Docker stops parsing its own flags at
// the container name, so options belonging to the command (for example `ls -la`) are not eaten.
func (d *DockerRuntime) buildExecArgs(name, workspacePath string, argv []string) []string {
	return dockerExecArgs(ttyFlag(TTYRequested(d.io)), name, workspacePath, argv)
}

func dockerExecArgs(ttyFlag, name, workspacePath string, argv []string) []string {
	args := []string{"exec", ttyFlag}
	if workspacePath != "" {
		args = append(args, "-w", workspacePath)
	}
	args = append(args, name)
	return append(args, argv...)
}

// startDetached brings a stopped container up without attaching a session to it, which is how
// ExecCommand makes a project's container exec-able for a one-shot command.
func (d *DockerRuntime) startDetached(name string) error {
	cmd := exec.Command("docker", "start", name)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("starting container %s: %w: %s", name, err, msg)
		}
		return fmt.Errorf("starting container %s: %w", name, err)
	}
	return nil
}

// ExecCommand runs argv once inside the container, starting a stopped container detached first
// and stopping it again afterwards so the project's container is left as it was found.
func (d *DockerRuntime) ExecCommand(name, workspacePath string, argv []string) error {
	// The container Glovebox starts here is stopped exactly once, whether the stop comes from the
	// interrupt guard or from the normal path at the end. Calling stop() while the guard is already
	// running it waits for it, so Glovebox never returns while a container it started is still
	// being brought down.
	var (
		stopOnce sync.Once
		stopErr  error
	)
	stop := func() { stopOnce.Do(func() { stopErr = d.stopQuickly(name) }) }

	started := !d.ContainerRunning(name)

	// The interrupt guard is armed before the container is started, so it covers the whole
	// start -> exec -> stop window. An interrupt that lands while `docker start` is still in flight
	// stops the container that start is bringing up; arming the guard only after the start had
	// returned left exactly such a container running.
	cancelWatch, interrupted := guardStartedContainer(started, stop)
	defer cancelWatch()

	// interruptedStatus reports the signal Glovebox was interrupted by as a command status, or nil
	// when this step ended on its own.
	interruptedStatus := func() error {
		sig := interrupted()
		if sig == nil {
			return nil
		}
		return &CommandExitError{Args: argv, Code: signalStatus(sig)}
	}

	if started {
		if err := d.startDetached(name); err != nil {
			cancelWatch()
			if status := interruptedStatus(); status != nil {
				// The interrupt is what ended the start, not the daemon. Report the signal, and wait
				// for the guard's stop of the container that start was bringing up rather than
				// returning around it.
				stop()
				return joinStopErr(status, stopErr)
			}
			// `docker start` failed on its own: a container Glovebox did not start is left alone.
			return err
		}
		if !d.ContainerRunning(name) {
			cancelWatch()
			if status := interruptedStatus(); status != nil {
				// The container is already gone because the guard stopped it (the daemon serializes
				// the stop right after the start it was waiting for), not because its init process
				// exited on its own.
				stop()
				return joinStopErr(status, stopErr)
			}
			return fmt.Errorf("%w: %s exited as soon as it was started", ErrContainerNotRunnable, name)
		}
	}

	cmd := exec.Command("docker", d.buildExecArgs(name, workspacePath, argv)...)
	cmd.Stdin = d.io.Stdin
	cmd.Stdout = d.io.Stdout
	cmd.Stderr = d.io.Stderr

	// `docker exec` exits with the command's status, so every non-zero code - 125 included - is
	// the command's own status here.
	err := execExitError(cmd.Run(), argv)

	// The command is over, so signals belong to the user again before the stop that follows: an
	// interrupt arriving during that ~1s stop kills Glovebox the way it would any other process
	// instead of being swallowed into the command's exit status. interrupted() still reports a
	// signal that arrived while the guard was armed.
	cancelWatch()

	if sig := interrupted(); sig != nil {
		// Glovebox stopped the command rather than the command failing on its own. Report the
		// interrupt as a shell would (130 for Ctrl-C, 143 for SIGTERM) instead of the status of a
		// child process Glovebox itself tore down.
		err = interruptedStatus()
	}

	if started {
		stop()
		if stopErr != nil {
			// Always report a container we started but could not stop.
			err = errors.Join(err, stopErr)
		}
	}
	return err
}

// joinStopErr keeps a command status in front while still reporting a container Glovebox started
// but could not stop.
func joinStopErr(status error, stopErr error) error {
	if stopErr == nil {
		return status
	}
	return errors.Join(status, stopErr)
}

// stopQuickly stops a container that ExecCommand started for a one-shot command. Its init
// process is the image's idle shell, which does not respond to SIGTERM, so a short grace period
// keeps the command from waiting out Docker's default 10 second timeout.
func (d *DockerRuntime) stopQuickly(name string) error {
	cmd := exec.Command("docker", "container", "stop", "-t", "1", name)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("stopping container %s: %w: %s", name, err, msg)
		}
		return fmt.Errorf("stopping container %s: %w", name, err)
	}
	return nil
}

// ValidateEnvValues reports the first value in env that `docker run --env-file` could not carry,
// naming variables only. It runs the same rules RunInteractive's formatEnvFile call enforces, so
// a caller can learn about an undeliverable value before it has removed or recreated a container.
// Docker's --env-file reader is a plain line scanner, so Unicode newlines beyond \r and \n are
// accepted here and rejected only by AppleRuntime.
func (d *DockerRuntime) ValidateEnvValues(env map[string]string) error {
	return validateEnvFile(env, envFileOptions{})
}

func (d *DockerRuntime) RunInteractive(cfg RunConfig) error {
	envPayload, err := formatEnvFile(cfg.Env, envFileOptions{})
	if err != nil {
		return err
	}

	args := d.buildRunArgs(cfg)
	cmd := exec.Command("docker", args...)
	cmd.Stdin = d.io.Stdin
	cmd.Stdout = d.io.Stdout
	cmd.Stderr = d.io.Stderr

	err = runWithEnvPipe(cmd, envPayload)
	if len(cfg.Command) > 0 {
		// A one-shot command: its exit status is the caller's to report.
		return runCLIExitError(err, cfg.Command)
	}
	return d.normalizeExitError(err)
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
