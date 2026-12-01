package cmd

import (
	"errors"
	"fmt"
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

// chatterStream hands the container runtime a stream for image-build output without capturing a
// fixed one: it resolves the destination on every write, so the stream a runtime was created with
// keeps following chatterToStderr even if the process later runs a different kind of command.
type chatterStream struct{}

func (chatterStream) Write(p []byte) (int, error) {
	return chatterWriter().Write(p)
}

// runtimeStdio builds the stdio the container runtime is created with. Stdin/Stdout/Stderr are the
// process streams; Build is glovebox's chatter stream, because an auto-built image's log is
// glovebox's commentary, not the output of a command that owns stdout.
func runtimeStdio() runtime.Stdio {
	return runtime.Stdio{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Build:  chatterStream{},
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
