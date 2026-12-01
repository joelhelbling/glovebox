package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/envfile"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
	"github.com/joelhelbling/glovebox/internal/ui"
	"github.com/spf13/cobra"
)

var (
	runFresh bool
	runRM    bool
	runYes   bool
	runEnv   []string

	// exitFunc is how a one-shot command's exit status becomes glovebox's own. Tests replace it.
	exitFunc = os.Exit

	// chatterToStderr is true while a one-shot command (everything after `--`) owns stdout. Every
	// piece of glovebox's own output then goes to stderr instead, so `glovebox run -- cmd | pipe`
	// receives only the command's output. Set at the top of runRun, reset in tests.
	chatterToStderr = false
)

// errStdinOwnedByCommand is returned wherever glovebox would have to prompt but the stdin belongs
// to the one-shot command being run. Callers wrap it with the guidance the user actually needs;
// runRun and runBuild silence usage for it the same way the --fresh guard does.
var errStdinOwnedByCommand = errors.New("glovebox does not prompt while a command owns stdin")

// chatterf prints a line of glovebox chatter: yellow on stdout for an interactive session, and
// plain text on stderr in command mode, where stdout belongs to the command being run.
func chatterf(format string, args ...any) {
	if chatterToStderr {
		fmt.Fprintf(os.Stderr, format, args...)
		return
	}
	colorYellow.Printf(format, args...)
}

// chatterBlock prints an already-rendered block (banners, warnings, summaries): verbatim on stdout
// for an interactive session, verbatim on stderr in command mode.
func chatterBlock(rendered string) {
	if chatterToStderr {
		fmt.Fprint(os.Stderr, rendered)
		return
	}
	fmt.Print(rendered)
}

// chatterGreenf prints a success line (built images, written files): green on stdout for an
// interactive session, plain text on stderr in command mode.
func chatterGreenf(format string, args ...any) {
	if chatterToStderr {
		fmt.Fprintf(os.Stderr, format, args...)
		return
	}
	colorGreen.Printf(format, args...)
}

// chatterPlainf prints an uncolored line: verbatim on stdout for an interactive session, verbatim
// on stderr in command mode.
func chatterPlainf(format string, args ...any) {
	if chatterToStderr {
		fmt.Fprintf(os.Stderr, format, args...)
		return
	}
	fmt.Printf(format, args...)
}

// chatterln prints a whole yellow line. It exists only to preserve shape: color.Println writes the
// ANSI reset *before* the newline it appends, color.Printf writes it after, so a call site that was
// Println-shaped before these helpers existed stays byte-for-byte what it was. Use it for whole
// messages; use chatterf when the format string carries its own newline or trailing blank line.
func chatterln(a ...any) {
	if chatterToStderr {
		fmt.Fprintln(os.Stderr, a...)
		return
	}
	colorYellow.Println(a...)
}

// chatterGreenln is chatterln for the green success variant of chatterGreenf.
func chatterGreenln(a ...any) {
	if chatterToStderr {
		fmt.Fprintln(os.Stderr, a...)
		return
	}
	colorGreen.Println(a...)
}

// chatterPlainln is chatterln without the colour: the shape a plain fmt.Println call site had.
func chatterPlainln(a ...any) {
	if chatterToStderr {
		fmt.Fprintln(os.Stderr, a...)
		return
	}
	fmt.Println(a...)
}

// chatterWriter is the stream glovebox's own output belongs on, for the case where that output is
// produced by handing a stream to something else (build's `diff` subprocess).
func chatterWriter() *os.File {
	if chatterToStderr {
		return os.Stderr
	}
	return os.Stdout
}

// promptBlockedByCommand reports whether an interactive prompt would eat the stdin that a
// one-shot command (everything after `--`) is holding. When it is true, glovebox explains instead
// of asking, and reads nothing.
func promptBlockedByCommand() bool {
	return chatterToStderr && !runtime.StdinIsTerminal()
}

var runCmd = &cobra.Command{
	Use:   "run [directory] [-- command ...]",
	Short: "Run glovebox container with a mounted directory",
	Long: `Run the glovebox container with the specified directory mounted as workspace.

If no directory is specified, the current directory is used.

The command will:
1. Check for a project profile (.glovebox/profile.yaml) and use that image
2. Fall back to glovebox:base if no project profile exists
3. Build images automatically if they don't exist

Each project gets its own persistent container. Any changes you make to the
container (installing tools, configuring editors, etc.) are preserved in the
container's writable layer. After exiting, you'll be shown a summary of changes
if any were detected.

Use --fresh to recreate the project's persistent container from the current
image (pass -y/--yes to skip confirmation prompts).
Use --rm to launch an ephemeral container that is removed on exit without
touching the project's persistent container.
Use -e NAME=VALUE (repeatable) to inject or override an environment variable
on a new container (takes precedence over .glovebox/env, ~/.glovebox/env, and
passthrough_env).

Everything after -- is a command to run inside the container instead of opening
an interactive shell, for example:

  glovebox run -- claude -c "Do the thing"
  glovebox run --fresh -- make test

The command is passed to the container as an argument list, so quoting and
options belong to it and not to glovebox. Its exit status becomes glovebox's
exit status.`,
	Args: validateRunArgs,
	RunE: runRun,
}

// validateRunArgs keeps cobra's own wording for the interactive form - `glovebox run a b` still
// fails with "accepts at most 1 arg(s), received 2" - and only adds the rule specific to command
// mode: at most one directory may appear before the `--` terminator. Cobra resolves the
// terminator (ArgsLenAtDash) while parsing flags, so it is already available here.
func validateRunArgs(c *cobra.Command, args []string) error {
	if dash := c.ArgsLenAtDash(); dash >= 0 {
		if dash > 1 {
			return fmt.Errorf("expected at most one directory before --, got %d arguments: %s", dash, strings.Join(args[:dash], " "))
		}
		return nil
	}
	return cobra.MaximumNArgs(1)(c, args)
}

func init() {
	bindRunFlags()
	runCmd.MarkFlagsMutuallyExclusive("fresh", "rm")
	rootCmd.AddCommand(runCmd)
}

// bindRunFlags binds runCmd's flags to the package variables. It is separate from init so tests can
// rebind after rebuilding the flag set: pflag records the position of `--` when a FlagSet is
// created, not when it is parsed, so a flag set reused across several invocations in one process
// keeps reporting the previous invocation's ArgsLenAtDash.
func bindRunFlags() {
	runCmd.Flags().BoolVar(&runFresh, "fresh", false, "Recreate the project's persistent container from the current image")
	runCmd.Flags().BoolVar(&runRM, "rm", false, "Run an ephemeral container that is automatically removed on exit")
	runCmd.Flags().BoolVarP(&runYes, "yes", "y", false, "Skip confirmation prompts (e.g., when using --fresh)")
	runCmd.Flags().StringArrayVarP(&runEnv, "env", "e", nil, "Set or override an environment variable (NAME=VALUE, repeatable; applies to new containers)")
}

func runRun(cmd *cobra.Command, args []string) error {
	if runFresh && runRM {
		return fmt.Errorf("--fresh and --rm cannot be used together")
	}

	// Split at `--`: everything after it is a command to run inside the container. It stays an
	// argument list end to end - no shell re-splits or re-quotes it.
	argsLenAtDash := -1
	if cmd != nil {
		argsLenAtDash = cmd.ArgsLenAtDash()
	}

	chatterToStderr = argsLenAtDash >= 0

	targetDir, command, splitErr := splitRunArgs(args, argsLenAtDash)
	if splitErr != nil {
		if cmd != nil {
			cmd.SilenceUsage = true
		}
		return splitErr
	}

	var cliOverrides []envfile.Entry
	for _, raw := range runEnv {
		entry, err := envfile.ParseFlag(raw)
		if err != nil {
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return err
		}
		cliOverrides = append(cliOverrides, entry)
	}

	if err := ensureRuntime(); err != nil {
		return err
	}

	// Resolve to absolute path
	absPath, err := filepath.Abs(targetDir)
	if err != nil {
		return fmt.Errorf("resolving path: %w", err)
	}

	// Verify directory exists
	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Errorf("directory not found: %s", absPath)
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", absPath)
	}

	// A read-only look at the persistent container says what this run is about to do to it, and only a
	// run that is about to create a container has environment values to deliver. Inspecting is read-only,
	// so it can happen before the image decision instead of after it - but it is only good for that
	// decision: the state used to act on the container is read again below, after whatever the image
	// decision took (a build, the first-run wizard).
	containerName := docker.ContainerName(absPath)
	var preFlightState *runtime.ContainerState
	if !runRM {
		preFlightState, err = rt.InspectContainer(containerName)
		if err != nil {
			return fmt.Errorf("inspecting container %s: %w", containerName, err)
		}
	}

	// The values destined for the runtime's --env-file pipe are checked before anything is disturbed:
	// --fresh is about to delete a container and a missing image is about to be built, and a value the
	// runtime cannot encode should fail before either happens, not after. A run that keeps an existing
	// container delivers no values at all - its environment was fixed when the container was created - so
	// it is not blocked by a value that only the pipe would have rejected.
	if runRM || runFresh || preFlightState == nil || !preFlightState.Exists {
		pendingValues, err := resolveRunEnvValues(absPath, cliOverrides)
		if err != nil {
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return err
		}
		if err := validateEnvFileValues(pendingValues); err != nil {
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return err
		}
	}

	// Determine which image to use (and fetch its current digest in one inspect call). On a first run
	// this is also where the base-profile wizard writes ~/.glovebox/profile.yaml - including the
	// passthrough_env it has just asked the user about - so the environment this run delivers is resolved
	// only after it returns.
	imageName, imageDigest, err := determineImage(absPath)
	if err != nil {
		if (errors.Is(err, ErrAborted) || errors.Is(err, errStdinOwnedByCommand)) && cmd != nil {
			cmd.SilenceUsage = true
		}
		return err
	}

	envRes, err := resolveRunEnv(absPath, cliOverrides)
	if err != nil {
		if cmd != nil {
			cmd.SilenceUsage = true
		}
		return err
	}

	dirName := filepath.Base(absPath)
	// Mount workspace at /<dirName> so the prompt shows the project name
	workspacePath := "/" + dirName

	// Determine OS from profile
	osName := getEffectiveOS(absPath)

	// Ephemeral mode (--rm): distinct container name, never touches persistent container
	if runRM {
		containerName := docker.EphemeralContainerName(absPath, os.Getpid())
		stateMounts, err := resolveProjectStateMounts(absPath, true)
		if err != nil {
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return err
		}
		if err := verifyStateMountsBeforeRun(stateMounts); err != nil {
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return err
		}

		banner := ui.NewBanner()
		chatterBlock(banner.Render(ui.BannerInfo{
			Workspace:       collapsePath(absPath),
			OS:              osName,
			Runtime:         rt.Name(),
			Image:           imageName,
			Container:       containerName,
			ContainerStatus: "ephemeral",
			PassthroughEnv:  envRes.BannerEntries(),
			StateMounts:     agentstate.BannerEntries(stateMounts),
		}))

		printProfileDriftWarnings(absPath)
		printEnvWarnings(envRes)
		printStateUIDWarning(stateMounts)

		// Ephemeral containers are removed by the runtime, so there is no container left to
		// summarize afterwards - just mirror the command's exit status.
		return reportCommandStatus(rt.RunInteractive(buildRunConfig(containerName, imageName, absPath, workspacePath, true, command, envRes, stateMounts)), nil)
	}

	// Persistent mode. The container is inspected again here rather than reusing the read above: an
	// auto-build or the first-run wizard can take long enough for another session to create, start or
	// remove this container, and acting on a state that old would either fail with a name conflict or
	// start something that is not there.
	state, err := rt.InspectContainer(containerName)
	if err != nil {
		return fmt.Errorf("inspecting container %s: %w", containerName, err)
	}

	// Handle --fresh: remove existing stopped container before recreating
	if runFresh && state.Exists {
		if state.Running {
			return fmt.Errorf("container %s is currently running; exit the running session before using --fresh", containerName)
		}

		if !runYes {
			// In command mode stdin belongs to the command, so there is nothing to confirm with
			// unless the caller already said yes.
			if len(command) > 0 && !runtime.StdinIsTerminal() {
				if cmd != nil {
					cmd.SilenceUsage = true
				}
				return fmt.Errorf("--fresh with a command needs -y/--yes: the confirmation prompt would consume the command's input")
			}
			if err := confirmFreshDiscard(containerName, workspacePath); err != nil {
				if errors.Is(err, ErrAborted) && cmd != nil {
					cmd.SilenceUsage = true
				}
				return err
			}
		}

		if err := rt.RemoveContainer(containerName); err != nil {
			return fmt.Errorf("removing container: %w", err)
		}
		state = &runtime.ContainerState{Exists: false}
	}

	// Container environment is fixed at creation; do not silently ignore -e on an existing container.
	if len(cliOverrides) > 0 && state.Exists {
		names := uniqueOverrideNames(cliOverrides)
		if cmd != nil {
			cmd.SilenceUsage = true
		}
		return fmt.Errorf(
			`cannot apply -e (%s) to existing container %s: container environment is set at creation. Run "glovebox run --fresh" or "glovebox reset" to recreate it (or use --rm for a one-off container)`,
			strings.Join(names, ", "),
			containerName,
		)
	}

	// Determine container status for banner
	var containerStatus string
	if state.Running {
		containerStatus = "running"
	} else if state.Exists {
		containerStatus = "existing"
	} else {
		containerStatus = "new"
	}

	// Show injected env vars (name and source only) and persisted state mounts in banner when creating a new container
	var bannerEnv []string
	var stateMounts []agentstate.Mount
	if !state.Exists {
		bannerEnv = envRes.BannerEntries()
		stateMounts, err = resolveProjectStateMounts(absPath, true)
		if err != nil {
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return err
		}
		if err := verifyStateMountsBeforeRun(stateMounts); err != nil {
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return err
		}
	}

	// Display the banner
	banner := ui.NewBanner()
	chatterBlock(banner.Render(ui.BannerInfo{
		Workspace:       collapsePath(absPath),
		OS:              osName,
		Runtime:         rt.Name(),
		Image:           imageName,
		Container:       containerName,
		ContainerStatus: containerStatus,
		PassthroughEnv:  bannerEnv,
		StateMounts:     agentstate.BannerEntries(stateMounts),
	}))

	// Print non-blocking profile drift and env-file safety warnings
	printProfileDriftWarnings(absPath)
	printEnvWarnings(envRes)
	if !state.Exists {
		printStateUIDWarning(stateMounts)
	}

	// Print stale container warnings for existing containers (not freshly recreated)
	if state.Exists && !runFresh {
		cDrift := checkContainerDrift(absPath, state, imageDigest)
		prompt := ui.NewPrompt()
		if cDrift.ImageStale {
			chatterBlock(prompt.RenderWarning(fmt.Sprintf(
				`Container was created from an older version of %s. Run "glovebox run --fresh" or "glovebox reset" to recreate it.`,
				imageName,
			)))
		}
		if cDrift.HasEnvDrift() {
			chatterBlock(prompt.RenderWarning(fmt.Sprintf(
				`Container environment is out of date (%s). Run "glovebox run --fresh" or "glovebox reset" to recreate it.`,
				cDrift.FormatEnvSummary(),
			)))
		}
		if cDrift.StateErr != nil {
			chatterBlock(prompt.RenderWarning(fmt.Sprintf(
				`Could not check persisted state mounts: %v`,
				cDrift.StateErr,
			)))
		} else if cDrift.HasStateDrift() {
			chatterBlock(prompt.RenderWarning(fmt.Sprintf(
				`Container persisted state mounts are out of date (%s). Run "glovebox run --fresh" or "glovebox reset" to recreate it.`,
				cDrift.FormatStateSummary(),
			)))
		}
	}

	// One-shot command mode: run the command in the container instead of attaching a shell.
	if len(command) > 0 {
		return runCommandInContainer(containerName, imageName, absPath, workspacePath, state, command, envRes, stateMounts)
	}

	if state.Running {
		// Container is already running - attach to it
		colorYellow.Printf("Attaching to running container...\n")
		return attachToContainer(containerName, absPath, workspacePath)
	}

	if state.Exists {
		// Container exists but stopped - start it
		if err := startContainer(containerName, absPath, workspacePath); err != nil {
			return err
		}
	} else {
		// Create new persistent container
		if err := createAndStartContainerWithEnv(containerName, imageName, absPath, workspacePath, false, envRes, stateMounts); err != nil {
			return err
		}
	}

	// After container exits, check for changes and show exit summary
	return handlePostExit(containerName, imageName, workspacePath)
}

// resolveRunEnvValues resolves only what travels through the runtime's --env-file pipe - the env files
// and the -e overrides - which is everything the runtime's value rules apply to. Host passthrough
// variables are handed over name-only and their host values are never validated, so leaving the
// passthrough lookup out keeps the up-front check exactly as wide as what is delivered, and does not
// load the global profile an extra time. CheckWarnings is off: these warnings are reported from the
// resolution that runs after the image decision, and computing them here too would run the git safety
// subprocesses on every creating run for nothing.
func resolveRunEnvValues(absPath string, cliOverrides []envfile.Entry) (*envfile.Resolution, error) {
	return envfile.Resolve(envfile.ResolveOptions{
		ProjectDir:    absPath,
		CLIOverrides:  cliOverrides,
		CheckWarnings: false,
		DisplayPath:   collapsePath,
	})
}

func resolveRunEnv(absPath string, cliOverrides []envfile.Entry) (*envfile.Resolution, error) {
	passthroughEnv, err := profile.EffectivePassthroughEnv(absPath)
	if err != nil {
		chatterf("Warning: could not load passthrough env: %v\n", err)
		passthroughEnv = nil
	}
	return envfile.Resolve(envfile.ResolveOptions{
		ProjectDir:       absPath,
		PassthroughNames: passthroughEnv,
		CLIOverrides:     cliOverrides,
		CheckWarnings:    true,
		DisplayPath:      collapsePath,
	})
}

// envFileValues returns the resolved values that are destined for the runtime's --env-file pipe:
// every variable except the host passthrough ones, which are handed to the runtime name-only so
// their unmodified host values (possibly multi-line, non-UTF-8 or oversized) are inherited by the
// container instead of rewritten by glovebox. buildRunConfig builds RunConfig.Env with this same
// helper, so what gets validated up front is exactly what gets delivered.
func envFileValues(envRes *envfile.Resolution) map[string]string {
	values := map[string]string{}
	if envRes == nil {
		return values
	}
	for _, v := range envRes.Vars {
		if v.Source == envfile.SourceHost {
			continue
		}
		values[v.Name] = v.Value
	}
	return values
}

// validateEnvFileValues asks the runtime, before glovebox touches a container, whether the values
// it is about to deliver can travel through its --env-file mechanism at all. runRun calls it only for
// runs that are about to create a container. The error is returned
// unchanged: it names variables only, never values. Runtimes that do not report the rules (a test
// double, for instance) are skipped, exactly as the optional CommandRunner capability is.
func validateEnvFileValues(envRes *envfile.Resolution) error {
	validator, canValidate := runtime.AsEnvValidator(rt)
	if !canValidate {
		return nil
	}
	return validator.ValidateEnvValues(envFileValues(envRes))
}

func uniqueOverrideNames(overrides []envfile.Entry) []string {
	seen := make(map[string]bool, len(overrides))
	names := make([]string, 0, len(overrides))
	for _, e := range overrides {
		if !seen[e.Key] {
			seen[e.Key] = true
			names = append(names, e.Key)
		}
	}
	sort.Strings(names)
	return names
}

func printEnvWarnings(envRes *envfile.Resolution) {
	if envRes == nil || len(envRes.Warnings) == 0 {
		return
	}
	prompt := ui.NewPrompt()
	for _, w := range envRes.Warnings {
		chatterBlock(prompt.RenderWarning(w))
	}
}

func printProfileDriftWarnings(absPath string) {
	warnings := collectProfileDriftWarnings(absPath, rt)
	if len(warnings) == 0 {
		return
	}
	prompt := ui.NewPrompt()
	for _, w := range warnings {
		chatterBlock(prompt.RenderWarning(w))
	}
}

func confirmFreshDiscard(containerName, workspacePath string) error {
	if rt.Capabilities().SupportsDiff {
		changes, err := getContainerDiff(containerName)
		if err != nil {
			chatterf("Warning: could not check container for uncommitted changes: %v\n", err)
			chatterBlock("Discard existing container and start fresh? [y/N]: ")
			if !confirmPrompt() {
				chatterBlock("Aborted.\n")
				return ErrAborted
			}
			return nil
		}

		summary := summarizeChangesWithMounts(changes, workspacePath, containerPersistMountPaths(containerName))
		if len(summary) == 0 {
			return nil
		}

		chatterln("⚠ Container has uncommitted changes:")
		for _, item := range summary {
			chatterBlock(fmt.Sprintf("  - %s\n", item))
		}
		chatterBlock("Discard uncommitted changes and start fresh? [y/N]: ")
		if !confirmPrompt() {
			chatterBlock("Aborted.\n")
			return ErrAborted
		}
		return nil
	}

	// Runtime does not support filesystem diff (e.g., Apple Containers):
	// prompt because Glovebox cannot prove the container has no uncommitted changes.
	chatterf("⚠ Cannot inspect uncommitted changes on %s.\n", rt.Name())
	chatterBlock("Discard existing container and start fresh? [y/N]: ")
	if !confirmPrompt() {
		chatterBlock("Aborted.\n")
		return ErrAborted
	}
	return nil
}

// splitRunArgs splits cobra's positional arguments at the `--` terminator. Before it, at most
// one workspace directory is accepted; after it is the command and its own arguments, which
// glovebox never re-parses.
//
// argsLenAtDash is cobra's index into args where the post-`--` arguments begin, or -1 when the
// command line had no `--`.
func splitRunArgs(args []string, argsLenAtDash int) (string, []string, error) {
	dirArgs := args
	var command []string

	if argsLenAtDash >= 0 {
		dirArgs = args[:argsLenAtDash]
		command = args[argsLenAtDash:]
		if len(command) == 0 {
			return ".", nil, fmt.Errorf("no command given after --")
		}
	}

	if len(dirArgs) > 1 {
		return ".", nil, fmt.Errorf("expected at most one directory before --, got %d arguments: %s", len(dirArgs), strings.Join(dirArgs, " "))
	}

	targetDir := "."
	if len(dirArgs) > 0 {
		targetDir = dirArgs[0]
	}
	return targetDir, command, nil
}

// runCommandInContainer runs a one-shot command in the project's container instead of opening an
// interactive session, then shows the same change summary an interactive session would and exits
// with the command's status.
func runCommandInContainer(containerName, imageName, absPath, workspacePath string, state *runtime.ContainerState, command []string, envRes *envfile.Resolution, stateMounts []agentstate.Mount) error {
	runner, canExec := runtime.AsCommandRunner(rt)

	if !state.Exists {
		cfg := buildRunConfig(containerName, imageName, absPath, workspacePath, false, command, envRes, stateMounts)

		// Create the container without running anything, so it keeps the image's default shell as
		// its init process: the command runs the same way it would in an existing container, and a
		// later `glovebox run` still opens a shell instead of replaying this command.
		if canExec {
			if err := runner.CreateDetached(cfg); err != nil {
				if !errors.Is(err, runtime.ErrNotSupported) {
					return err
				}
				// No way to create a container without running it (Apple Containers): run the
				// command as the container's init process instead.
				return runCommandAsInitProcess(cfg, containerName, imageName, workspacePath)
			}
			return reportCommandStatus(runner.ExecCommand(containerName, workspacePath, command), func() error {
				return handlePostExit(containerName, imageName, workspacePath)
			})
		}
		return runCommandAsInitProcess(cfg, containerName, imageName, workspacePath)
	}

	if !canExec {
		return fmt.Errorf("the %s runtime cannot run a command in an existing container; run interactively, or use --rm to run it in a throwaway container", rt.Name())
	}

	runErr := runner.ExecCommand(containerName, workspacePath, command)
	if errors.Is(runErr, runtime.ErrContainerNotRunnable) {
		return fmt.Errorf("%w; try \"glovebox run --fresh -- %s\" to run it in a container created for the command, or --rm for a throwaway container", runErr, strings.Join(command, " "))
	}

	return reportCommandStatus(runErr, func() error {
		return handlePostExit(containerName, imageName, workspacePath)
	})
}

// runCommandAsInitProcess runs the command as the container's init process, for runtimes that
// cannot create a container without running it. The command becomes the container's recorded
// default process.
func runCommandAsInitProcess(cfg runtime.RunConfig, containerName, imageName, workspacePath string) error {
	return reportCommandStatus(rt.RunInteractive(cfg), func() error {
		return handlePostExit(containerName, imageName, workspacePath)
	})
}

// reportCommandStatus makes a one-shot command's exit status glovebox's own exit code. The
// postExit summary runs first so a failed command still reports the changes it made. A failure
// that is not a command status is returned unchanged, as it would be for an interactive session.
func reportCommandStatus(err error, postExit func() error) error {
	var statusErr *runtime.CommandExitError
	if errors.As(err, &statusErr) {
		if postExit != nil {
			if summaryErr := postExit(); summaryErr != nil {
				chatterf("Warning: %v\n", summaryErr)
			}
		}
		// The command already reported its own failure; glovebox only mirrors its status.
		exitFunc(statusErr.Code)
		return nil
	}
	if err != nil {
		return err
	}
	if postExit != nil {
		return postExit()
	}
	return nil
}

// attachToContainer attaches to a running container
func attachToContainer(containerName, absPath, workspacePath string) error {
	return rt.Attach(containerName, workspacePath, getEffectiveShell(absPath))
}

// startContainer starts an existing stopped container
func startContainer(name, hostPath, workspacePath string) error {
	return rt.StartInteractive(name)
}

// createAndStartContainerWithEnv creates a new container with resolved env vars and
// persisted state mounts, stamping metadata labels for drift detection.
func createAndStartContainerWithEnv(name, imageName, hostPath, workspacePath string, remove bool, envRes *envfile.Resolution, stateMounts []agentstate.Mount) error {
	return rt.RunInteractive(buildRunConfig(name, imageName, hostPath, workspacePath, remove, nil, envRes, stateMounts))
}

// buildRunConfig assembles the runtime configuration for a project container, applying
// resolved env vars (from -e, project/global env files, and passthrough_env), persisted
// state directory mounts, and metadata labels (names/paths only, never values).
// When command is non-empty it is the argv to run inside the container instead of the
// image's default interactive shell.
func buildRunConfig(name, imageName, hostPath, workspacePath string, remove bool, command []string, envRes *envfile.Resolution, stateMounts []agentstate.Mount) runtime.RunConfig {
	// Env-file and -e values travel via the --env-file pipe so values stay off argv, off disk, and
	// out of the host container CLI process environment. envFileValues is the same map the up-front
	// validation checks, so what is validated and what is delivered cannot diverge.
	env := envFileValues(envRes)
	var passthroughEnv []string
	var injectedKeys []string
	var cliKeys []string
	if envRes != nil {
		for _, v := range envRes.Vars {
			if v.Source == envfile.SourceHost {
				// Host passthrough variables are already in the unmodified host client
				// environment, so pass name-only `-e NAME` to inherit byte-for-byte
				// (preserving multi-line, non-UTF-8, and large host values).
				passthroughEnv = append(passthroughEnv, v.Name)
			}
		}
		injectedKeys = envRes.Keys()
		cliKeys = envRes.CLIOverrideKeys()
	}

	// Non-secret internal variable managed by glovebox; passed via plain `-e` so runs
	// without env files or -e flags do not need the --env-file /dev/fd/3 pipe.
	publicEnv := map[string]string{
		"MISE_TRUSTED_CONFIG_PATHS": fmt.Sprintf("%s:%s/**", workspacePath, workspacePath),
	}

	var mounts []runtime.VolumeMount
	for _, sm := range stateMounts {
		mounts = append(mounts, runtime.VolumeMount{
			HostPath:      sm.HostPath,
			ContainerPath: sm.ContainerPath,
		})
	}

	labels := map[string]string{
		runtime.PassthroughEnvLabel: strings.Join(injectedKeys, ","),
		runtime.PersistMountsLabel:  agentstate.FormatMountLabel(stateMounts),
	}
	if len(cliKeys) > 0 {
		labels[runtime.CLIEnvLabel] = strings.Join(cliKeys, ",")
	}

	return runtime.RunConfig{
		ContainerName:  name,
		ImageName:      imageName,
		HostPath:       hostPath,
		WorkspacePath:  workspacePath,
		Mounts:         mounts,
		Env:            env,
		PassthroughEnv: passthroughEnv,
		PublicEnv:      publicEnv,
		Labels:         labels,
		Hostname:       "glovebox",
		Remove:         remove,
		Command:        command,
	}
}

// handlePostExit shows a summary of container changes (no prompt)
func handlePostExit(containerName, imageName, workspacePath string) error {
	// Get the diff
	changes, err := getContainerDiff(containerName)
	if err != nil {
		// Don't fail on diff errors, just show simple exit
		prompt := ui.NewPrompt()
		chatterBlock(prompt.RenderExitSummary(nil))
		return nil
	}

	// Filter and summarize changes (excluding persisted state mountpoints)
	summary := summarizeChangesWithMounts(changes, workspacePath, containerPersistMountPaths(containerName))

	// Display the exit summary (with or without changes)
	prompt := ui.NewPrompt()
	chatterBlock(prompt.RenderExitSummary(summary))

	return nil
}

// getContainerDiff returns the filesystem changes in a container
func getContainerDiff(name string) ([]string, error) {
	caps := rt.Capabilities()
	if !caps.SupportsDiff {
		return nil, nil
	}

	diffs, err := rt.Diff(name)
	if err != nil {
		return nil, err
	}

	var changes []string
	for _, d := range diffs {
		changes = append(changes, fmt.Sprintf("%s %s", d.ChangeType, d.Path))
	}
	return changes, nil
}

// noisePatterns contains substrings that indicate a noisy file
var noisePatterns = []string{
	// Shell history files
	".bash_history",
	".zsh_history",
	".local/share/fish/fish_history",
	".zsh_sessions",
	".history",
	// Cache directories
	"/.cache/",
	"/.cache",
	// Temp files
	"/tmp/",
	"/var/tmp/",
	// Lock files
	".lock",
	".pid",
	// Editor swap/backup files
	".swp",
	".swo",
	"~",
	// Logs
	"/var/log/",
	// Package manager caches
	"/var/cache/",
	"/var/lib/apt/",
	"/var/lib/dpkg/",
	// Shell state
	"/.local/share/recently-used",
}

// homeNoiseAddedPaths are exact paths under a user's home directory (/home/dev/ or /root/)
// observed to be auto-created by shells on a no-op first startup. They are filtered only
// when added ("A") so modifications ("C"), deletions ("D"), and matching paths outside
// home directories (e.g. /srv/dotfiles/.config/fish/..., /etc/zsh/.zcompdump) are still
// reported.
//
// Deliberate trade-offs:
//   - ~/.config/fish/config.fish is NOT listed here (it is pre-created by the fish mods at
//     image build so no-op sessions stay clean while any user edit to config.fish is always
//     reported as "C" and never dropped by `run --fresh`).
//   - ~/.config/fish/fish_variables is filtered only on "A" (auto-created on first startup
//     by fish 3.x on Alpine and Fedora); edits to a committed fish_variables ("C") are still
//     reported, while first-session `set -U` / `fish_add_path` before committing shares that
//     newly-created file (an inherent trade-off of pattern filtering vs. a baseline snapshot).
var homeNoiseAddedPaths = map[string]bool{
	"/home/dev/.zcompdump":                              true,
	"/root/.zcompdump":                                  true,
	"/home/dev/.local/share/fish":                       true,
	"/root/.local/share/fish":                           true,
	"/home/dev/.local/share/fish/generated_completions": true,
	"/root/.local/share/fish/generated_completions":     true,
	"/home/dev/.config/fish/functions":                  true,
	"/root/.config/fish/functions":                      true,
	"/home/dev/.config/fish/completions":                true,
	"/root/.config/fish/completions":                    true,
	"/home/dev/.config/fish/conf.d":                     true,
	"/root/.config/fish/conf.d":                         true,
	"/home/dev/.config/fish/fish_variables":             true,
	"/root/.config/fish/fish_variables":                 true,
}

// homeNoiseAddedParentDirs are standard XDG/shell parent directories under home that may
// be newly added ("A") solely to hold shell startup files (e.g. ~/.local/share created
// for ~/.local/share/fish/fish_history). They are collapsed only when every recorded
// descendant beneath them is noisy; arbitrary user directories (e.g. /home/dev/notes)
// are never collapsed.
var homeNoiseAddedParentDirs = map[string]bool{
	"/home/dev/.local":       true,
	"/home/dev/.local/share": true,
	"/home/dev/.config":      true,
	"/home/dev/.config/fish": true,
	"/root/.local":           true,
	"/root/.local/share":     true,
	"/root/.config":          true,
	"/root/.config/fish":     true,
}

// isNoiseFile returns true if a path is a noisy file (not considering parent dirs)
func isNoiseFile(path string) bool {
	for _, pattern := range noisePatterns {
		if strings.Contains(path, pattern) {
			return true
		}
	}
	return false
}

// isNoiseEntry returns true if a diff entry (changeType + path) is shell/system noise.
func isNoiseEntry(changeType, path string) bool {
	if changeType == "A" && homeNoiseAddedPaths[path] {
		return true
	}
	return isNoiseFile(path)
}

// isWorkspacePath returns true if path matches "/workspace" or workspacePath.
func isWorkspacePath(path, workspacePath string) bool {
	if path == "/workspace" || strings.HasPrefix(path, "/workspace/") {
		return true
	}
	wp := strings.TrimRight(workspacePath, "/")
	if wp != "" && (path == wp || strings.HasPrefix(path, wp+"/")) {
		return true
	}
	return false
}

// filterNoise takes all changes and returns only meaningful ones.
// It automatically filters parent directories if all their descendants are noise.
func filterNoise(changes []string, workspacePath string) []string {
	return filterNoiseWithMounts(changes, workspacePath, nil)
}

// filterNoiseWithMounts filters shell/cache noise as well as container-layer mountpoint
// entries created by Docker when bind-mounting persisted state directories (and any
// intermediate parent directories created solely to hold those mountpoints).
func filterNoiseWithMounts(changes []string, workspacePath string, persistMountPaths []string) []string {
	mountPathSet := make(map[string]bool, len(persistMountPaths))
	mountParentSet := make(map[string]bool)
	for _, mp := range persistMountPaths {
		cleaned := strings.TrimRight(mp, "/")
		if cleaned == "" {
			continue
		}
		mountPathSet[cleaned] = true
		parts := strings.Split(cleaned, "/")
		for i := 2; i < len(parts); i++ {
			anc := strings.Join(parts[:i], "/")
			if anc != "" && anc != "/home" && anc != "/home/dev" {
				mountParentSet[anc] = true
			}
		}
	}

	// First pass: identify all noisy file paths
	noisyPaths := make(map[string]bool)
	allPaths := make(map[string]string) // path -> change type

	for _, change := range changes {
		parts := strings.SplitN(change, " ", 2)
		if len(parts) != 2 {
			continue
		}
		changeType := parts[0]
		path := parts[1]

		// Skip workspace (on host)
		if isWorkspacePath(path, workspacePath) {
			continue
		}

		allPaths[path] = changeType

		if isNoiseEntry(changeType, path) || (mountPathSet[path] && (changeType == "A" || changeType == "C")) {
			noisyPaths[path] = true
		}
	}

	// Second pass: mark parent directories of noisy files as noisy too.
	// - "C" (changed) ancestor dirs are marked noisy because Docker marks parent dirs
	//   changed whenever a child is written.
	// - "A" (added) ancestor dirs are marked noisy ONLY for known home XDG/shell parent
	//   directories (homeNoiseAddedParentDirs) or parent dirs of persisted state mountpoints
	//   when every recorded descendant beneath them is noisy.
	addedAncestors := make(map[string]bool)
	for noisyPath := range noisyPaths {
		parts := strings.Split(noisyPath, "/")
		for i := 1; i < len(parts); i++ {
			parentPath := strings.Join(parts[:i], "/")
			if parentPath == "" {
				continue
			}
			changeType, exists := allPaths[parentPath]
			if !exists || noisyPaths[parentPath] {
				continue
			}
			if changeType == "C" {
				noisyPaths[parentPath] = true
			} else if changeType == "A" && (homeNoiseAddedParentDirs[parentPath] || mountParentSet[parentPath]) {
				addedAncestors[parentPath] = true
			}
		}
	}

	if len(addedAncestors) > 0 {
		ancestors := make([]string, 0, len(addedAncestors))
		for p := range addedAncestors {
			ancestors = append(ancestors, p)
		}
		sort.Slice(ancestors, func(i, j int) bool {
			return len(ancestors[i]) > len(ancestors[j])
		})
		for _, parent := range ancestors {
			prefix := parent + "/"
			allDescendantsNoisy := true
			for p := range allPaths {
				if strings.HasPrefix(p, prefix) && !noisyPaths[p] {
					allDescendantsNoisy = false
					break
				}
			}
			if allDescendantsNoisy {
				noisyPaths[parent] = true
			}
		}
	}

	// Third pass: collect non-noisy changes
	var result []string
	for _, change := range changes {
		parts := strings.SplitN(change, " ", 2)
		if len(parts) != 2 {
			continue
		}
		path := parts[1]

		if isWorkspacePath(path, workspacePath) {
			continue
		}

		if !noisyPaths[path] {
			result = append(result, change)
		}
	}

	return result
}

// isNoiseChange returns true for changes that are expected every session
// and don't represent meaningful modifications worth mentioning
func isNoiseChange(path string) bool {
	return isNoiseFile(path)
}

// summarizeChanges filters and summarizes container changes for display.
// Returns nil if only noise changes were detected.
func summarizeChanges(changes []string, workspacePath string) []string {
	return summarizeChangesWithMounts(changes, workspacePath, nil)
}

// summarizeChangesWithMounts filters noise (including persisted state mountpoints) and
// summarizes remaining container changes for display.
func summarizeChangesWithMounts(changes []string, workspacePath string, persistMountPaths []string) []string {
	// Filter out noise first
	meaningful := filterNoiseWithMounts(changes, workspacePath, persistMountPaths)
	if len(meaningful) == 0 {
		return nil
	}

	var brewPackages []string
	var configFiles []string
	var otherChanges []string

	for _, change := range meaningful {
		parts := strings.SplitN(change, " ", 2)
		if len(parts) != 2 {
			continue
		}
		changeType := parts[0]
		path := parts[1]

		// Categorize the change
		switch {
		case strings.Contains(path, "/.linuxbrew/Cellar/"):
			// Homebrew package
			cellarParts := strings.Split(path, "/Cellar/")
			if len(cellarParts) > 1 {
				pkgParts := strings.Split(cellarParts[1], "/")
				if len(pkgParts) > 0 {
					brewPackages = append(brewPackages, pkgParts[0])
				}
			}
		case strings.Contains(path, "/home/dev/.") || strings.Contains(path, "/root/."):
			// Dotfile/config file
			pathParts := strings.Split(path, "/")
			if len(pathParts) > 0 {
				filename := pathParts[len(pathParts)-1]
				if changeType == "A" {
					configFiles = append(configFiles, "added "+filename)
				} else if changeType == "C" {
					configFiles = append(configFiles, "modified "+filename)
				} else if changeType == "D" {
					configFiles = append(configFiles, "deleted "+filename)
				}
			}
		default:
			// Other meaningful change
			if changeType == "A" {
				otherChanges = append(otherChanges, "added "+path)
			} else if changeType == "C" {
				otherChanges = append(otherChanges, "modified "+path)
			} else if changeType == "D" {
				otherChanges = append(otherChanges, "deleted "+path)
			}
		}
	}

	var result []string

	// Dedupe and add brew packages
	seen := make(map[string]bool)
	for _, pkg := range brewPackages {
		if !seen[pkg] {
			seen[pkg] = true
			result = append(result, "brew install "+pkg)
		}
	}

	// Dedupe and add config files (limit to 5)
	seen = make(map[string]bool)
	configCount := 0
	for _, cf := range configFiles {
		if !seen[cf] && configCount < 5 {
			seen[cf] = true
			result = append(result, cf)
			configCount++
		}
	}
	if len(configFiles) > 5 {
		result = append(result, fmt.Sprintf("...and %d more config changes", len(configFiles)-5))
	}

	// Add other changes (limit to 3)
	if len(otherChanges) > 0 {
		limit := 3
		if len(otherChanges) < limit {
			limit = len(otherChanges)
		}
		result = append(result, otherChanges[:limit]...)
		if len(otherChanges) > 3 {
			result = append(result, fmt.Sprintf("...and %d more changes", len(otherChanges)-3))
		}
	}

	return result
}

// commitContainer commits container changes to its image
func commitContainer(containerName, imageName string) error {
	return rt.Commit(containerName, imageName)
}

// deleteContainer removes a container without printing
func deleteContainer(containerName string) error {
	return rt.RemoveContainer(containerName)
}

// determineImage figures out which image to use for the given directory and returns
// its name and current digest. Auto-builds only when ErrImageNotFound is returned.
func determineImage(dir string) (string, string, error) {
	// Check for project profile
	projectProfile, err := profile.LoadProject(dir)
	if err != nil {
		return "", "", fmt.Errorf("checking project profile: %w", err)
	}

	if projectProfile != nil {
		// Project profile exists - use project image
		imageName := projectProfile.ImageName()

		imgDigest, err := rt.GetImageDigest(imageName)
		if err == nil {
			return imageName, imgDigest, nil
		}
		if !errors.Is(err, runtime.ErrImageNotFound) {
			return "", "", fmt.Errorf("checking project image %s: %w", imageName, err)
		}

		// Ensure base image / global profile exists before building project image
		if _, baseErr := rt.GetImageDigest("glovebox:base"); errors.Is(baseErr, runtime.ErrImageNotFound) {
			if err := ensureGlobalProfileHandoff(); err != nil {
				return "", "", err
			}
		} else if baseErr != nil {
			return "", "", fmt.Errorf("checking base image glovebox:base: %w", baseErr)
		}

		chatterf("Project image %s not found. Building...\n\n", imageName)
		if err := buildProjectImage(projectProfile); err != nil {
			return "", "", fmt.Errorf("building project image: %w", err)
		}
		chatterBlock("\n")

		imgDigest, _ = rt.GetImageDigest(imageName)
		return imageName, imgDigest, nil
	}

	// No project profile - use base image
	imgDigest, err := rt.GetImageDigest("glovebox:base")
	if err == nil {
		return "glovebox:base", imgDigest, nil
	}
	if !errors.Is(err, runtime.ErrImageNotFound) {
		return "", "", fmt.Errorf("checking base image glovebox:base: %w", err)
	}

	if err := ensureGlobalProfileHandoff(); err != nil {
		return "", "", err
	}

	chatterln("Base image glovebox:base not found. Building...")
	if err := buildBaseImage(); err != nil {
		return "", "", fmt.Errorf("building base image: %w", err)
	}
	chatterBlock("\n")

	imgDigest, _ = rt.GetImageDigest("glovebox:base")
	return "glovebox:base", imgDigest, nil
}

// ensureGlobalProfileHandoff ensures ~/.glovebox/profile.yaml exists before building
// glovebox:base, prompting the user to run 'glovebox init --base' if it is missing.
func ensureGlobalProfileHandoff() error {
	globalProfile, err := profile.LoadGlobal()
	if err != nil {
		return fmt.Errorf("checking global profile: %w", err)
	}
	if globalProfile != nil {
		return nil
	}

	// Command mode never gets the wizard, terminal stdin or not: in a `glovebox run -- cmd > file`
	// the menu would be printed into the caller's redirect and the answer collected from a stdin the
	// user is not looking at. Tell the user to set up a base profile instead.
	if chatterToStderr {
		return fmt.Errorf("no glovebox base profile found; run 'glovebox init --base' first: %w", errStdinOwnedByCommand)
	}

	reader := bufio.NewReader(promptReader)
	chatterBlock("No glovebox base profile found.\n")
	chatterBlock("Run 'glovebox init --base' now to set up your base environment? [Y/n]: ")

	line, readErr := reader.ReadString('\n')
	answer := strings.TrimSpace(strings.ToLower(line))
	if (readErr != nil && answer == "") || (answer != "" && answer != "y" && answer != "yes") {
		return fmt.Errorf("no glovebox profile found.\nRun 'glovebox init --base' to create a global profile first")
	}

	if err := runInteractiveBaseInit(reader); err != nil {
		return err
	}

	globalProfile, err = profile.LoadGlobal()
	if err != nil {
		return fmt.Errorf("checking global profile: %w", err)
	}
	if globalProfile == nil {
		return ErrAborted
	}

	return nil
}
