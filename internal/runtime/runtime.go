// Package runtime abstracts container runtimes (Docker, Apple Containers, etc.)
package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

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

// PersistMountsLabel stores the comma-separated sorted list of persisted state mounts
// ("shared:/home/dev/.claude" or "isolated:/home/dev/.claude") stamped at container
// creation time so drift detection can warn when mods' persist declarations change.
const PersistMountsLabel = "glovebox.persist_mounts"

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

// EnvValidator reports whether a map of values can be delivered through this runtime's
// --env-file mechanism, before any container work is done. Errors name variables only.
//
// Like CommandRunner this is an optional capability: callers must check for it, because not every
// runtime (or test double) implements it. It exists so a caller that is about to delete, recreate
// or otherwise disturb a container can find out that one of its values is undeliverable - a
// newline, a NUL byte, an oversized line - before it has already done the damage, instead of
// learning it from the container CLI after the old container is gone.
type EnvValidator interface {
	ValidateEnvValues(env map[string]string) error
}

// AsEnvValidator reports whether rt can validate --env-file values up front.
func AsEnvValidator(rt Runtime) (EnvValidator, bool) {
	validator, ok := rt.(EnvValidator)
	return validator, ok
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

// VolumeMount describes an additional host-to-container directory bind mount.
type VolumeMount struct {
	HostPath      string
	ContainerPath string
}

// RunConfig holds the parameters for creating and running a new container.
type RunConfig struct {
	ContainerName  string
	ImageName      string
	HostPath       string
	WorkspacePath  string
	Mounts         []VolumeMount     // Additional directory bind mounts (e.g., persisted agent state)
	Env            map[string]string // Pre-resolved key=value pairs (env files / -e); passed via --env-file pipe
	PassthroughEnv []string          // Host variable names inherited verbatim via name-only `-e NAME`
	PublicEnv      map[string]string // Non-secret Glovebox-internal vars (e.g. MISE_TRUSTED_CONFIG_PATHS); passed via `-e KEY=VALUE`
	Labels         map[string]string // Key=value container labels (--label)
	Hostname       string            // Docker: --hostname flag. Apple Containers: ignored (--name sets hostname).
	Remove         bool              // Pass --rm so the runtime removes the container on exit
	Command        []string          // Argv run as the container's init process instead of the image default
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

	// Build resolves, at the moment an image build starts, where the container CLI's build output is
	// written: a caller that carries a command's own output on Stdout keeps the (often long) build log out
	// of it. It is a function rather than a writer so the runtime can hand the container CLI a real process
	// file (os.Stdout / os.Stderr): os/exec gives a child a pipe for any stdout that is not an *os.File,
	// which would take the builder off the terminal and reorder its output against stderr. Returning nil
	// falls back to Stdout, which is what every other path - including a plain `glovebox build` - uses.
	Build func() io.Writer
}

// buildOutput returns the stream image-build output belongs on: whatever Build resolves to when the build
// starts, otherwise Stdout, exactly as before Build existed. Whatever it resolves to is handed to the
// container CLI unchanged, so a *os.File stays a *os.File. Only BuildImage writes here; container run, exec
// and attach output always goes to Stdout.
func (s Stdio) buildOutput() io.Writer {
	if s.Build != nil {
		if w := s.Build(); w != nil {
			return w
		}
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

// envPipeFDPath is the child-side path of the read end of the pipe passed as cmd.ExtraFiles[0]
// (file descriptor 3 on Linux and macOS).
const envPipeFDPath = "/dev/fd/3"

// maxEnvFileLineBytes is the exclusive upper bound on a single KEY=VALUE line (excluding the
// trailing newline) passed via --env-file. Docker reads --env-file with bufio.Scanner using
// the default 64 KiB token buffer (65536 bytes including the newline), so lines of 65536 bytes
// or more fail with "bufio.Scanner: token too long".
const maxEnvFileLineBytes = 65536

type envFileOptions struct {
	// rejectUnicodeNewlines rejects Unicode newline characters beyond \r and \n
	// (VT U+000B, FF U+000C, NEL U+0085, LS U+2028, PS U+2029) that Swift Foundation's
	// CharacterSet.newlines splits on in Apple Containers' Parser.envFile.
	rejectUnicodeNewlines bool
}

func containsUnicodeNewline(s string) bool {
	for _, r := range s {
		switch r {
		case '\v', '\f', '\u0085', '\u2028', '\u2029':
			return true
		}
	}
	return false
}

// sortedEnvKeys returns env's variable names in sorted order, so both the validation report and
// the serialized payload are deterministic: the same input names the same problem every run.
func sortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// validateEnvFile reports the first entry that could not be carried by a --env-file line, checking
// names in sorted order. A nil or empty map is valid and reports nil.
//
// Errors name variables only, never values: a value Glovebox cannot deliver is usually a secret,
// and its contents do not belong in the message the user pastes into an issue.
//
// This is the single place the --env-file value rules live. formatEnvFile runs it before writing a
// single line, and the runtimes expose it as EnvValidator so a caller can ask before it touches a
// container.
func validateEnvFile(env map[string]string, opts envFileOptions) error {
	for _, k := range sortedEnvKeys(env) {
		if k == "" || !utf8.ValidString(k) || strings.ContainsAny(k, "=\r\n\x00 \t") || (opts.rejectUnicodeNewlines && containsUnicodeNewline(k)) {
			return fmt.Errorf("invalid environment variable name")
		}
		v := env[k]
		if !utf8.ValidString(v) {
			return fmt.Errorf("environment variable %s contains invalid UTF-8 bytes, which cannot be passed via --env-file", k)
		}
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("environment variable %s contains a newline, which cannot be passed via --env-file", k)
		}
		if strings.ContainsRune(v, 0) {
			return fmt.Errorf("environment variable %s contains a NUL byte, which cannot be passed via --env-file", k)
		}
		if opts.rejectUnicodeNewlines && containsUnicodeNewline(v) {
			return fmt.Errorf("environment variable %s contains a Unicode newline character, which cannot be passed via Apple Containers --env-file", k)
		}
		if len(k)+1+len(v) >= maxEnvFileLineBytes {
			return fmt.Errorf("environment variable %s exceeds the 64 KiB --env-file line limit", k)
		}
	}
	return nil
}

// formatEnvFile serializes env into the line-oriented KEY=VALUE format accepted by
// `docker --env-file` and Apple `container --env-file`. Keys are sorted for determinism.
// Invalid UTF-8, newlines, NUL bytes, and lines >= 64 KiB are rejected with name-only errors
// (never echoing variable values) by validateEnvFile, before any line is written.
func formatEnvFile(env map[string]string, opts envFileOptions) ([]byte, error) {
	if len(env) == 0 {
		return nil, nil
	}
	if err := validateEnvFile(env, opts); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	for _, k := range sortedEnvKeys(env) {
		buf.WriteString(k)
		buf.WriteByte('=')
		buf.WriteString(env[k])
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// appendRunMountArgs appends deterministic `-v <host>:<container>` flags for extra directory mounts.
func appendRunMountArgs(args []string, mounts []VolumeMount) []string {
	if len(mounts) == 0 {
		return args
	}
	sorted := make([]VolumeMount, 0, len(mounts))
	for _, m := range mounts {
		if m.HostPath == "" || m.ContainerPath == "" {
			continue
		}
		sorted = append(sorted, m)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ContainerPath != sorted[j].ContainerPath {
			return sorted[i].ContainerPath < sorted[j].ContainerPath
		}
		return sorted[i].HostPath < sorted[j].HostPath
	})
	for _, m := range sorted {
		args = append(args, "-v", fmt.Sprintf("%s:%s", m.HostPath, m.ContainerPath))
	}
	return args
}

// appendRunEnvArgs appends container environment flags in deterministic order:
//   - PublicEnv (non-secret Glovebox-internal vars) as `-e KEY=VALUE`
//   - PassthroughEnv (host-inherited vars not overridden by Env or PublicEnv) as name-only `-e NAME`
//   - Env (env-file / -e values) via `--env-file /dev/fd/3` when non-empty
func appendRunEnvArgs(args []string, cfg RunConfig) []string {
	if len(cfg.PublicEnv) > 0 {
		pubKeys := make([]string, 0, len(cfg.PublicEnv))
		for k := range cfg.PublicEnv {
			pubKeys = append(pubKeys, k)
		}
		sort.Strings(pubKeys)
		for _, k := range pubKeys {
			args = append(args, "-e", fmt.Sprintf("%s=%s", k, cfg.PublicEnv[k]))
		}
	}

	if len(cfg.PassthroughEnv) > 0 {
		seen := make(map[string]bool, len(cfg.PassthroughEnv))
		names := make([]string, 0, len(cfg.PassthroughEnv))
		for _, name := range cfg.PassthroughEnv {
			if name == "" || seen[name] {
				continue
			}
			if _, overridden := cfg.Env[name]; overridden {
				continue
			}
			if _, isPublic := cfg.PublicEnv[name]; isPublic {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			args = append(args, "-e", name)
		}
	}

	if len(cfg.Env) > 0 {
		args = append(args, "--env-file", envPipeFDPath)
	}
	return args
}

// runWithEnvPipe executes cmd with the unmodified host environment, feeding envPayload over a
// pipe inherited on fd 3 (/dev/fd/3) when len(envPayload) > 0. This keeps secret values off
// disk, out of CLI argv, and out of the host container CLI's own process environment.
func runWithEnvPipe(cmd *exec.Cmd, envPayload []byte) error {
	if len(envPayload) == 0 {
		return cmd.Run()
	}

	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("creating env pipe: %w", err)
	}

	cmd.ExtraFiles = append(cmd.ExtraFiles, r)
	if err := cmd.Start(); err != nil {
		_ = r.Close()
		_ = w.Close()
		return err
	}
	// Close the parent's copy of the read end immediately so the writer receives EPIPE if
	// the child exits before reading the pipe.
	_ = r.Close()

	closeW := sync.OnceFunc(func() { _ = w.Close() })
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_, _ = w.Write(envPayload)
		closeW()
	}()

	waitErr := cmd.Wait()
	// Close w once the child has exited so if a wrapper left a grandchild holding fd 3 open
	// without reading it, any blocked Write unblocks immediately instead of stalling.
	closeW()
	<-writeDone
	return waitErr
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
