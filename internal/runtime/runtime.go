// Package runtime abstracts container runtimes (Docker, Apple Containers, etc.)
package runtime

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/mattn/go-isatty"
)

// ErrNotSupported is returned when an operation is not supported by the runtime.
var ErrNotSupported = errors.New("operation not supported by this runtime")

// ErrUnknownRuntime is returned when an unrecognized runtime override is specified.
var ErrUnknownRuntime = errors.New("unknown runtime")

// ErrImageNotFound is returned by GetImageDigest when the requested image does not exist.
var ErrImageNotFound = errors.New("image not found")

// ErrContainerNotRunnable is returned by CommandRunner.ExecCommand when a stopped container
// cannot be used for a one-shot command: either its init process exits as soon as the container
// is started detached, or the runtime cannot start a container without attaching a session.
var ErrContainerNotRunnable = errors.New("container cannot be started for a one-shot command")

// CommandExitError reports that a command run inside a container exited with a non-zero status.
// Callers can surface that status as their own exit code with errors.As.
type CommandExitError struct {
	Args []string
	Code int
}

func (e *CommandExitError) Error() string {
	quoted := make([]string, len(e.Args))
	for i, arg := range e.Args {
		quoted[i] = strconv.Quote(arg)
	}
	return fmt.Sprintf("command %s exited with status %d", strings.Join(quoted, " "), e.Code)
}

// runCLIExitError converts a failed `docker run` / `container run` of a one-shot command into a
// CommandExitError carrying the exit status of the process that ran inside the container. The
// CLI's own diagnostics are already streamed to the user's stderr, so only the status is
// reported here.
//
// On the run path exit 125 is ambiguous: the container CLIs reserve it for their own failures
// (bad image, container name already in use, daemon problems), so it stays a plain error rather
// than pretending to be the command's status.
func runCLIExitError(err error, argv []string) error {
	return commandExitError(err, argv, true)
}

// execExitError converts a failed `docker exec` / `container exec` into a CommandExitError
// carrying the exit status of the process that ran inside the container.
//
// Unlike the run path, an exec subcommand only exits non-zero because of the process it started:
// the daemon has already accepted the container. Its status therefore IS the command's status,
// including for a command that itself exits 125.
func execExitError(err error, argv []string) error {
	return commandExitError(err, argv, false)
}

func commandExitError(err error, argv []string, runCLIReserves125 bool) error {
	if err == nil {
		return nil
	}
	var exitErr interface{ ExitCode() int }
	if !errors.As(err, &exitErr) {
		return err
	}
	code := exitErr.ExitCode()
	if code == 0 || (runCLIReserves125 && code == 125) {
		return err
	}
	return &CommandExitError{Args: argv, Code: code}
}

// stopOnSignal stops a container Glovebox started for a one-shot command if Glovebox itself is
// interrupted (Ctrl-C, CI timeout), so an interrupted command does not leave the container
// running with the command alive inside it. It returns the cancel function, which callers must
// run when the command finishes so the handler does not swallow later signals, and an interrupted
// function reporting the signal Glovebox was interrupted by (nil if it was not).
//
// It is best-effort: the stop function is expected to record its own failure, and stopping the
// container tears down the exec session running inside it, which is what unblocks the CLI call
// the command is running in. After the first interrupt, handling is dropped so a second one does
// what the user asked and terminates Glovebox.
func stopOnSignal(stop func(sig os.Signal)) (cancel func(), interrupted func() os.Signal) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})

	var mu sync.Mutex
	var received os.Signal

	go func() {
		select {
		case sig := <-ch:
			mu.Lock()
			if received == nil {
				received = sig
			}
			mu.Unlock()
			stop(sig)
			signal.Stop(ch)
		case <-done:
		}
	}()

	var canceled bool
	cancel = func() {
		if canceled {
			return
		}
		canceled = true
		signal.Stop(ch)
		close(done)
	}
	interrupted = func() os.Signal {
		mu.Lock()
		defer mu.Unlock()
		return received
	}
	return cancel, interrupted
}

// guardStartedContainer arms stopOnSignal for the window in which Glovebox is running a
// one-shot command in a container it started itself - the start, the command, and the stop that
// follows. The handler stops the container whatever part of that window the interrupt lands in.
//
// When started is false the guard is inert and interrupted always reports nil: a container
// Glovebox did not start is never stopped, because another session may be using it.
func guardStartedContainer(started bool, stop func()) (cancel func(), interrupted func() os.Signal) {
	if !started {
		return func() {}, func() os.Signal { return nil }
	}
	return stopOnSignal(func(sig os.Signal) { stop() })
}

// signalStatus reports an interrupt the way a shell does: 128 plus the signal number, so Ctrl-C
// becomes 130 and SIGTERM becomes 143. Glovebox uses it when it stopped a one-shot command by
// interrupting its container, so a script can tell "I was cancelled" from "the command failed".
func signalStatus(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}
	return 128 + int(syscall.SIGINT)
}

// PassthroughEnvLabel is the container label storing the comma-separated sorted list of
// injected variable names recorded at container creation time (by name only, never values).
const PassthroughEnvLabel = "glovebox.passthrough_env"

// CLIEnvLabel stores the comma-separated sorted list of variable names injected via
// `glovebox run -e` (by name only, never values), so env drift detection exempts
// intentional one-off overrides from permanent drift warnings.
const CLIEnvLabel = "glovebox.cli_env"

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

// CommandRunner is implemented by runtimes that can run a one-shot command in a container
// instead of an interactive shell. It is an optional capability: callers must check for it,
// because not every runtime (or test double) implements it.
type CommandRunner interface {
	// CreateDetached creates a container from cfg without starting its command, so a later
	// ExecCommand can run inside it and the container keeps the image's default init process.
	// Runtimes with no way to create a container without running it return ErrNotSupported.
	CreateDetached(cfg RunConfig) error

	// ExecCommand runs argv as a one-shot process inside the named container, starting the
	// container first if it is stopped and returning it to the state it was found in. It returns
	// *CommandExitError when the command itself exits with a non-zero status.
	ExecCommand(name, workspacePath string, argv []string) error
}

// AsCommandRunner reports whether rt supports one-shot command execution.
func AsCommandRunner(rt Runtime) (CommandRunner, bool) {
	runner, ok := rt.(CommandRunner)
	return runner, ok
}

// TTYRequested reports whether Glovebox is attached to a terminal on both stdin and stdout.
// Container CLIs refuse -t when their stdin is not a terminal, and a pseudo-TTY rewrites line
// endings in piped output, so Glovebox only asks for one when it is really at a terminal.
func TTYRequested(s Stdio) bool {
	return isTerminalStream(s.Stdin) && isTerminalStream(s.Stdout)
}

func isTerminalStream(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && isatty.IsTerminal(f.Fd())
}

// StdinIsTerminal reports whether the process is reading from a terminal. Callers use it to
// decide whether an interactive prompt is safe to show: when stdin is a pipe, a prompt would
// consume input that belongs to something else.
func StdinIsTerminal() bool {
	return isatty.IsTerminal(os.Stdin.Fd())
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
	Command       []string          // Argv run as the container's init process instead of the image default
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

	// Build is where the container CLI's image-build output is written: a caller that carries a
	// command's own output on Stdout keeps the (often long) build log out of it. nil falls back to
	// Stdout, which is what every other path - including a plain `glovebox build` - uses.
	Build io.Writer
}

// buildOutput returns the stream image-build output belongs on: Build when one was given,
// otherwise Stdout, exactly as before Build existed. Only BuildImage writes here; container run,
// exec and attach output always goes to Stdout.
func (s Stdio) buildOutput() io.Writer {
	if s.Build != nil {
		return s.Build
	}
	return s.Stdout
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

// mergeChildEnv returns a child process environment based on base with overrides applied.
// Existing entries in base whose keys appear in overrides are replaced so resolved values
// always win and secret values are passed via the child environment instead of CLI argv.
func mergeChildEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return nil
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, overridden := overrides[k]; overridden {
				continue
			}
		}
		out = append(out, entry)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s=%s", k, overrides[k]))
	}
	return out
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
