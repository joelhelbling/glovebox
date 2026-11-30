package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withFakeCLI puts a stand-in runtime CLI (docker, container) at the front of PATH for the
// duration of the test, so runtime methods that shell out can be exercised against exact
// CLI output without Docker or Apple Containers being installed.
//
// The fake prints stdout and stderr verbatim and exits with exitCode.
func withFakeCLI(t *testing.T, name, stdout, stderr string, exitCode int) {
	t.Helper()

	dir := t.TempDir()
	script := "#!/bin/sh\n"
	if stdout != "" {
		script += fmt.Sprintf("cat <<'GLOVEBOX_FAKE_STDOUT'\n%s\nGLOVEBOX_FAKE_STDOUT\n", stdout)
	}
	if stderr != "" {
		script += fmt.Sprintf("cat <<'GLOVEBOX_FAKE_STDERR' >&2\n%s\nGLOVEBOX_FAKE_STDERR\n", stderr)
	}
	script += fmt.Sprintf("exit %d\n", exitCode)

	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatalf("writing fake %s: %v", name, err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// withoutCLI removes every executable from PATH for the duration of the test so the runtime
// methods fail the way they do when the CLI itself is not installed.
func withoutCLI(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

// withFakeCLIScript installs a fake runtime CLI whose behavior is the given shell snippet. Each
// invocation is appended to a log file as a single line of arguments, so a test can assert which
// commands the runtime ran, in order, and with which argv.
//
// The snippet runs after the log line is written and may use $1, $2, ... to dispatch on the
// subcommand. The log path is returned.
func withFakeCLIScript(t *testing.T, name, snippet string) string {
	t.Helper()

	dir := t.TempDir()
	logPath := filepath.Join(dir, name+".log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$FAKE_CLI_LOG\"\n" + snippet + "\n"

	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatalf("writing fake %s: %v", name, err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLI_LOG", logPath)
	return logPath
}

// fakeCLICalls reads back the invocations recorded by withFakeCLIScript, one line per call.
func fakeCLICalls(t *testing.T, logPath string) []string {
	t.Helper()

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("reading fake CLI log: %v", err)
	}
	var calls []string
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line != "" {
			calls = append(calls, line)
		}
	}
	return calls
}

// notFoundMessagesAreReal / notFoundMessagesAreUnrelated group the CLI messages used by the
// image and container "missing" classifiers in both runtimes. They are copied from observed
// CLI output (Apple container CLI 1.7.1, Docker Engine 29.x) and from failures that merely
// happen to contain the words "not found".
var (
	// appleImageMissingMsg is what `container image inspect <missing>` prints (CLI 1.7.1).
	appleImageMissingMsg = "Error: image not found: docker.io/library/glovebox:glovebox-c807ead"

	// appleContainerMissingMsg is what `container inspect <missing>` prints (CLI 1.7.1).
	appleContainerMissingMsg = "Error: container not found: glovebox-nope-000"

	// dockerImageMissingMsg is what `docker image inspect <missing>` prints.
	dockerImageMissingMsg = "Error response from daemon: No such image: glovebox:base"

	// dockerObjectMissingMsg is what the generic `docker inspect <missing>` prints; it can
	// refer to either an image or a container.
	dockerObjectMissingMsg = "error: no such object: glovebox-nope-000"

	// dockerContainerMissingMsg is what `docker container inspect <missing>` prints.
	dockerContainerMissingMsg = "Error response from daemon: No such container: glovebox-nope-000"

	// unrelatedNotFoundMsgs are real failures that contain "not found" but say nothing about
	// the image or container being missing. Treating them as "missing" makes glovebox build
	// an image or create a container that the user never asked for.
	unrelatedNotFoundMsgs = []string{
		`exec: "container": executable file not found in $PATH`,
		`exec: "docker": executable file not found in $PATH`,
		`Error: buildx: driver not found`,
		`Error response from daemon: Get "https://registry-1.docker.io/v2/": dial tcp: lookup registry-1.docker.io on 127.0.0.53:53: no such host`,
		`Error: network not found: glovebox-net`,
		`Error: volume not found: glovebox-vol`,
		`Error: process not found`,
		`Error response from daemon: plugin "nvidia-container-toolkit" not found`,
		"Error: context deadline exceeded",
		"Error response from daemon: No such network: glovebox-net",
		"Error response from daemon: Could not find image in local storage: build failed",
	}
)

// waitForFakeCLILog blocks until the fake CLI has recorded an invocation containing want, so a
// test can interrupt Glovebox at an exact point in a sequence of CLI calls. It fails the test if
// the call never happens.
func waitForFakeCLILog(t *testing.T, logPath, want string) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for {
		if raw, err := os.ReadFile(logPath); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.Contains(line, want) {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fake CLI never ran a call containing %q", want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
