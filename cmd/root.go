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

// ensureRuntime lazily detects and initializes the container runtime.
func ensureRuntime() error {
	if rt != nil {
		return nil
	}

	result, err := runtime.Detect(effectiveRuntimeOverride(), runtime.Stdio{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		// An auto-built image's log is glovebox's commentary, not the command's output: when a
		// command owns stdout it belongs on stderr instead.
		Build: chatterWriter(),
	})
	if err != nil {
		return err
	}
	if result.FellBack {
		chatterf("%s\n", result.FallbackMsg)
		chatterf("\n")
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
