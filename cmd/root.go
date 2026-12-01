package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/spf13/cobra"
)

var (
	// rt is the active container runtime, lazily initialized by ensureRuntime.
	rt runtime.Runtime

	// runtimeOverride is set via the --runtime flag.
	runtimeOverride string
)

var rootCmd = &cobra.Command{
	Use:   "glovebox",
	Short: "A composable, sandboxed development environment",
	Long: `Glovebox creates sandboxed containers for running untrusted or
experimental code. It uses a mod-based system to compose your perfect
development environment from modular, reusable pieces.

Supports multiple container runtimes. Use --runtime to override auto-detection.`,
	Version:       Version,
	SilenceErrors: true,
	SilenceUsage:  true,
}

// effectiveRuntimeOverride returns the explicit --runtime flag value if set,
// otherwise falls back to the GLOVEBOX_RUNTIME environment variable.
func effectiveRuntimeOverride() string {
	if runtimeOverride != "" {
		return runtimeOverride
	}
	return strings.TrimSpace(os.Getenv("GLOVEBOX_RUNTIME"))
}

// chatterBuildOutput resolves the stream image-build output belongs on at the moment a build starts:
// glovebox's chatter stream, because an auto-built image's log is glovebox's commentary, not the output of
// a command that owns stdout. It is a function rather than a writer so the runtime can hand the container
// CLI a real process file - os.Stdout or os.Stderr - instead of a wrapper, which would make os/exec give
// the builder a pipe instead of the terminal fd.
func chatterBuildOutput() io.Writer {
	return chatterWriter()
}

// runtimeStdio builds the stdio the container runtime is created with. Stdin/Stdout/Stderr are the
// process streams; Build resolves to glovebox's chatter stream on every build, so it keeps following
// chatterToStderr even if the process later runs a different kind of command.
func runtimeStdio() runtime.Stdio {
	return runtime.Stdio{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Build:  chatterBuildOutput,
	}
}

// printRuntimeFallback prints the auto-detection notice: the message as one whole yellow line, then a
// blank line (uncoloured) to separate it from whatever glovebox prints next.
func printRuntimeFallback(msg string) {
	chatterln(msg)
	chatterPlainln()
}

// ensureRuntime lazily detects and initializes the container runtime.
func ensureRuntime() error {
	if rt != nil {
		return nil
	}

	result, err := runtime.Detect(effectiveRuntimeOverride(), runtimeStdio())
	if err != nil {
		return err
	}
	if result.FellBack {
		printRuntimeFallback(result.FallbackMsg)
	}
	rt = result.Runtime
	return nil
}

func init() {
	rootCmd.PersistentFlags().StringVar(&runtimeOverride, "runtime", "", "Container runtime to use (apple, docker; or set GLOVEBOX_RUNTIME)")
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		if !errors.Is(err, ErrAborted) {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}
