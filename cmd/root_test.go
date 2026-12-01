package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRuntimeStdioBuildStreamFollowsChatterMode covers the stream ensureRuntime hands the container
// runtime for image-build output. It is resolved per write rather than captured once, so the Stdio a
// runtime was created with keeps following chatterToStderr even if the mode changes afterwards.
func TestRuntimeStdioBuildStreamFollowsChatterMode(t *testing.T) {
	resetRunGlobals(t) // saves and restores chatterToStderr (and rt)

	stdio := runtimeStdio()
	if stdio.Build == nil {
		t.Fatal("runtimeStdio must hand the runtime a Build stream, or an auto-build log lands on the stdout a command owns")
	}
	if stdio.Stdin != os.Stdin {
		t.Error("runtimeStdio must pass os.Stdin through")
	}
	if stdio.Stdout != os.Stdout {
		t.Error("runtimeStdio must pass os.Stdout through")
	}
	if stdio.Stderr != os.Stderr {
		t.Error("runtimeStdio must pass os.Stderr through")
	}

	// What Build resolves to has to be the process stream itself: os/exec gives a child a pipe for any
	// stdout that is not an *os.File, so a wrapper here would take the container CLI's builder off the
	// terminal.
	chatterToStderr = false
	if got := stdio.Build(); got != io.Writer(os.Stdout) {
		t.Errorf("outside command mode Build() = %T, want os.Stdout itself", got)
	}
	chatterToStderr = true
	if got := stdio.Build(); got != io.Writer(os.Stderr) {
		t.Errorf("in command mode Build() = %T, want os.Stderr itself", got)
	}

	// One Stdio value, built before either mode was set, used in both: the destination is decided at
	// build time, per build.
	chatterToStderr = false
	stdout, stderr, err := captureRunStreams(t, func() error {
		_, err := io.WriteString(stdio.Build(), "build log\n")
		return err
	})
	if err != nil {
		t.Fatalf("writing through Build: %v", err)
	}
	if stdout != "build log\n" || stderr != "" {
		t.Errorf("outside command mode Build must write to stdout, got stdout=%q stderr=%q", stdout, stderr)
	}

	chatterToStderr = true
	stdout, stderr, err = captureRunStreams(t, func() error {
		_, err := io.WriteString(stdio.Build(), "build log\n")
		return err
	})
	if err != nil {
		t.Fatalf("writing through Build in command mode: %v", err)
	}
	if stderr != "build log\n" || stdout != "" {
		t.Errorf("while a command owns stdout Build must write to stderr, got stdout=%q stderr=%q", stdout, stderr)
	}
}

// TestRuntimeFallbackChatterShapes pins the shape ensureRuntime prints a runtime-fallback notice in:
// a whole yellow line (colour closed before the newline) followed by a genuinely blank line with no
// colour codes in it.
func TestRuntimeFallbackChatterShapes(t *testing.T) {
	resetRunGlobals(t)
	forceColourForTest(t)

	stdout, stderr, err := captureRunStreams(t, func() error {
		printRuntimeFallback("Note: Using Docker runtime.")
		return nil
	})
	if err != nil {
		t.Fatalf("chatter: %v", err)
	}
	const want = "\x1b[33mNote: Using Docker runtime.\x1b[0m\n\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q (reset before the newline, then an uncoloured blank line)", stdout, want)
	}
	if stderr != "" {
		t.Errorf("interactive chatter must stay on stdout, got %q", stderr)
	}

	chatterToStderr = true
	stdout, stderr, err = captureRunStreams(t, func() error {
		printRuntimeFallback("Note: Using Docker runtime.")
		return nil
	})
	if err != nil {
		t.Fatalf("chatter in command mode: %v", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing while a command owns it", stdout)
	}
	const wantStderr = "Note: Using Docker runtime.\n\n"
	if stderr != wantStderr {
		t.Errorf("stderr = %q, want %q (plain text, no colour codes)", stderr, wantStderr)
	}
}

// TestEnsureRuntimeWiresBuildOutputToChatter runs ensureRuntime against a fake docker CLI and checks
// the image-build log the runtime produces lands where glovebox's own chatter belongs: on stdout for
// an interactive session, on stderr while a `--` command owns stdout.
func TestEnsureRuntimeWiresBuildOutputToChatter(t *testing.T) {
	resetRunGlobals(t)

	fakeDir := t.TempDir()
	fakeCLI := filepath.Join(fakeDir, "docker")
	if err := os.WriteFile(fakeCLI, []byte("#!/bin/sh\nif [ \"$1\" = build ]; then echo FAKE-BUILD-LOG; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GLOVEBOX_RUNTIME", "docker")
	origOverride := runtimeOverride
	runtimeOverride = ""
	t.Cleanup(func() { runtimeOverride = origOverride })

	contextDir := t.TempDir()
	dockerfilePath := filepath.Join(contextDir, "Dockerfile")
	if err := os.WriteFile(dockerfilePath, []byte("FROM scratch\n"), 0644); err != nil {
		t.Fatal(err)
	}

	for _, commandMode := range []bool{false, true} {
		rt = nil // force ensureRuntime to build a runtime with the stdio under test
		chatterToStderr = commandMode

		stdout, stderr, err := captureRunStreams(t, func() error {
			if err := ensureRuntime(); err != nil {
				return err
			}
			return rt.BuildImage(dockerfilePath, contextDir, "glovebox:stdio-test")
		})
		if err != nil {
			t.Fatalf("commandMode=%v: %v\nstdout:\n%s\nstderr:\n%s", commandMode, err, stdout, stderr)
		}

		if commandMode {
			if !strings.Contains(stderr, "FAKE-BUILD-LOG") {
				t.Errorf("command mode: the build log must be on stderr, got stdout=%q stderr=%q", stdout, stderr)
			}
			if strings.Contains(stdout, "FAKE-BUILD-LOG") {
				t.Errorf("command mode: the build log leaked into the stdout the command owns: %q", stdout)
			}
			continue
		}

		if !strings.Contains(stdout, "FAKE-BUILD-LOG") {
			t.Errorf("interactive: the build log must be on stdout, got stdout=%q stderr=%q", stdout, stderr)
		}
		if strings.Contains(stderr, "FAKE-BUILD-LOG") {
			t.Errorf("interactive: the build log must not move to stderr: %q", stderr)
		}
	}
}
