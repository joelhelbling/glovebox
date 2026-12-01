package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDockerRuntime_IDAndName(t *testing.T) {
	rt := NewDocker(Stdio{})
	if rt.ID() != "docker" {
		t.Errorf("expected 'docker', got %q", rt.ID())
	}
	if rt.Name() != "Docker" {
		t.Errorf("expected 'Docker', got %q", rt.Name())
	}
}

func TestDockerRuntime_notFoundHelpers(t *testing.T) {
	t.Run("image helper", func(t *testing.T) {
		for _, msg := range []string{dockerImageMissingMsg, dockerObjectMissingMsg} {
			if !isDockerImageNotFound(msg) {
				t.Errorf("expected %q to be recognized as a missing image", msg)
			}
		}
		if isDockerImageNotFound("Cannot connect to the Docker daemon") {
			t.Error("daemon error should not be treated as image not found")
		}
		if isDockerImageNotFound(dockerContainerMissingMsg) {
			t.Error("container missing message should not be treated as image not found")
		}
		for _, msg := range unrelatedNotFoundMsgs {
			if isDockerImageNotFound(msg) {
				t.Errorf("unrelated %q should not be treated as image not found", msg)
			}
		}
	})

	t.Run("container helper", func(t *testing.T) {
		for _, msg := range []string{dockerContainerMissingMsg, dockerObjectMissingMsg} {
			if !isDockerContainerNotFound(msg) {
				t.Errorf("expected %q to be recognized as a missing container", msg)
			}
		}
		if isDockerContainerNotFound("Cannot connect to the Docker daemon") {
			t.Error("daemon error should not be treated as container not found")
		}
		if isDockerContainerNotFound(dockerImageMissingMsg) {
			t.Error("image missing message should not be treated as container not found")
		}
		for _, msg := range unrelatedNotFoundMsgs {
			if isDockerContainerNotFound(msg) {
				t.Errorf("unrelated %q should not be treated as container not found", msg)
			}
		}
	})
}

// TestDockerRuntime_GetImageDigest_notFoundMatching exercises the classifier through the CLI
// boundary: only a missing-image message may become ErrImageNotFound (which callers act on by
// building), every other failure must surface as an error.
func TestDockerRuntime_GetImageDigest_notFoundMatching(t *testing.T) {
	t.Run("real daemon not found message maps to ErrImageNotFound", func(t *testing.T) {
		withFakeCLI(t, "docker", "", dockerImageMissingMsg, 1)
		got, err := NewDocker(Stdio{}).GetImageDigest("glovebox:base")
		if !errors.Is(err, ErrImageNotFound) {
			t.Errorf("expected ErrImageNotFound, got %v", err)
		}
		if got != "" {
			t.Errorf("expected empty digest, got %q", got)
		}
	})

	t.Run("no such object message maps to ErrImageNotFound", func(t *testing.T) {
		withFakeCLI(t, "docker", "", dockerObjectMissingMsg, 1)
		if _, err := NewDocker(Stdio{}).GetImageDigest("glovebox:base"); !errors.Is(err, ErrImageNotFound) {
			t.Errorf("expected ErrImageNotFound, got %v", err)
		}
	})

	t.Run("message on stdout maps to ErrImageNotFound", func(t *testing.T) {
		withFakeCLI(t, "docker", dockerImageMissingMsg, "", 1)
		if _, err := NewDocker(Stdio{}).GetImageDigest("glovebox:base"); !errors.Is(err, ErrImageNotFound) {
			t.Errorf("expected ErrImageNotFound, got %v", err)
		}
	})

	t.Run("missing docker CLI is an error, not a missing image", func(t *testing.T) {
		withoutCLI(t)
		_, err := NewDocker(Stdio{}).GetImageDigest("glovebox:base")
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
		if errors.Is(err, ErrImageNotFound) {
			t.Errorf("a missing CLI must not report ErrImageNotFound: %v", err)
		}
	})

	for _, msg := range append(append([]string{}, unrelatedNotFoundMsgs...), dockerContainerMissingMsg) {
		t.Run("unrelated failure is returned as an error: "+msg, func(t *testing.T) {
			withFakeCLI(t, "docker", "", msg, 1)
			_, err := NewDocker(Stdio{}).GetImageDigest("glovebox:base")
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if errors.Is(err, ErrImageNotFound) {
				t.Errorf("must not report ErrImageNotFound for %q", msg)
			}
			if !strings.Contains(err.Error(), msg) {
				t.Errorf("expected daemon message in error, got %v", err)
			}
		})
	}
}

// TestDockerRuntime_InspectContainer_notFoundMatching exercises the container classifier
// through the CLI boundary: only a container-not-found message may report Exists:false with no
// error (callers then create the container); any other failure must be returned.
func TestDockerRuntime_InspectContainer_notFoundMatching(t *testing.T) {
	t.Run("real daemon not found message reports missing container", func(t *testing.T) {
		withFakeCLI(t, "docker", "", dockerContainerMissingMsg, 1)
		st, err := NewDocker(Stdio{}).InspectContainer("glovebox-nope-000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st == nil || st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})

	t.Run("no such object message reports missing container", func(t *testing.T) {
		withFakeCLI(t, "docker", "", dockerObjectMissingMsg, 1)
		st, err := NewDocker(Stdio{}).InspectContainer("glovebox-nope-000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st == nil || st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})

	t.Run("message on stdout reports missing container", func(t *testing.T) {
		withFakeCLI(t, "docker", dockerContainerMissingMsg, "", 1)
		st, err := NewDocker(Stdio{}).InspectContainer("glovebox-nope-000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st == nil || st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})

	t.Run("exit 0 with empty array reports missing container", func(t *testing.T) {
		withFakeCLI(t, "docker", "[]", "", 0)
		st, err := NewDocker(Stdio{}).InspectContainer("glovebox-nope-000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st == nil || st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})

	t.Run("missing docker CLI is an error, not a missing container", func(t *testing.T) {
		withoutCLI(t)
		st, err := NewDocker(Stdio{}).InspectContainer("glovebox-nope-000")
		if err == nil {
			t.Fatalf("expected an error, got nil (state=%+v)", st)
		}
		if st != nil {
			t.Errorf("expected no container state, got %+v", st)
		}
	})

	for _, msg := range append(append([]string{}, unrelatedNotFoundMsgs...), dockerImageMissingMsg) {
		t.Run("unrelated failure is returned as an error: "+msg, func(t *testing.T) {
			withFakeCLI(t, "docker", "", msg, 1)
			st, err := NewDocker(Stdio{}).InspectContainer("glovebox-nope-000")
			if err == nil {
				t.Fatalf("expected an error, got nil (state=%+v)", st)
			}
			if st != nil {
				t.Errorf("expected no container state for a failed inspect, got %+v", st)
			}
			if !strings.Contains(err.Error(), msg) {
				t.Errorf("expected daemon message in error, got %v", err)
			}
		})
	}
}

func TestDockerRuntime_parseDockerContainerInspect(t *testing.T) {
	t.Run("running container with env and labels", func(t *testing.T) {
		raw := `[{
			"Image": "sha256:11112222",
			"State": {"Running": true},
			"Config": {
				"Env": ["KEY=val=ue", "EMPTY="],
				"Labels": {"glovebox.passthrough_env": "KEY"}
			}
		}]`
		st, err := parseDockerContainerInspect([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Exists || !st.Running {
			t.Errorf("expected Exists=true, Running=true, got %+v", st)
		}
		if st.ImageDigest != "sha256:11112222" {
			t.Errorf("ImageDigest = %q, want sha256:11112222", st.ImageDigest)
		}
		if st.Env["KEY"] != "val=ue" || st.Env["EMPTY"] != "" {
			t.Errorf("unexpected Env: %+v", st.Env)
		}
		if st.Labels[PassthroughEnvLabel] != "KEY" {
			t.Errorf("unexpected Labels: %+v", st.Labels)
		}
	})

	t.Run("stopped container with null env and labels", func(t *testing.T) {
		raw := `[{"Image": "sha256:aaa", "State": {"Running": false}, "Config": {"Env": null, "Labels": null}}]`
		st, err := parseDockerContainerInspect([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Exists || st.Running {
			t.Errorf("expected Exists=true, Running=false, got %+v", st)
		}
		if st.Env == nil || st.Labels == nil {
			t.Error("expected non-nil Env and Labels maps")
		}
	})

	t.Run("empty array returns Exists false", func(t *testing.T) {
		st, err := parseDockerContainerInspect([]byte(`[]`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})
}

func TestDockerRuntime_buildRunArgs(t *testing.T) {
	rt := NewDocker(Stdio{})

	t.Run("basic args", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "my-container",
			ImageName:     "my-image:latest",
			HostPath:      "/home/user/project",
			WorkspacePath: "/project",
			Hostname:      "glovebox",
		})

		argsStr := strings.Join(args, " ")
		// An interactive run always gets a pseudo-TTY, whether Glovebox is at a terminal or not.
		for _, want := range []string{
			"run", "-it",
			"--name my-container",
			"-v /home/user/project:/project",
			"-w /project",
			"--hostname glovebox",
		} {
			if !strings.Contains(argsStr, want) {
				t.Errorf("expected %q in args, got: %s", want, argsStr)
			}
		}

		// Image should be last
		if args[len(args)-1] != "my-image:latest" {
			t.Errorf("expected image as last arg, got %q", args[len(args)-1])
		}
	})

	t.Run("only a run carrying a command is terminal-aware", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Command:       []string{"make", "test"},
		})
		// Stdio{} is not a terminal, so `docker run` must not be given a -t it would refuse.
		if args[1] != "-i" {
			t.Errorf("expected -i for a command run without a terminal, got %v", args)
		}
		if ttyIO := (Stdio{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}); TTYRequested(ttyIO) {
			args := NewDocker(ttyIO).buildRunArgs(RunConfig{
				ContainerName: "test",
				ImageName:     "test:latest",
				HostPath:      "/path",
				WorkspacePath: "/workspace",
				Command:       []string{"make", "test"},
			})
			if args[1] != "-it" {
				t.Errorf("expected -it for a command run at a terminal, got %v", args)
			}
		}
	})

	t.Run("env vars pass via --env-file pipe, passthrough via name-only -e, public via -e KEY=VALUE", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName:  "test",
			ImageName:      "test:latest",
			HostPath:       "/path",
			WorkspacePath:  "/workspace",
			Env:            map[string]string{"API_KEY": "super-secret-value-123", "FOO": "bar-secret-456"},
			PassthroughEnv: []string{"HOST_PEM", "FOO", "HOST_PEM"}, // FOO overridden by Env; duplicate HOST_PEM deduped
			PublicEnv:      map[string]string{"MISE_TRUSTED_CONFIG_PATHS": "/workspace:/workspace/**"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "--env-file "+envPipeFDPath) {
			t.Errorf("expected --env-file %s in args, got: %s", envPipeFDPath, argsStr)
		}
		if !strings.Contains(argsStr, "-e MISE_TRUSTED_CONFIG_PATHS=/workspace:/workspace/**") {
			t.Errorf("expected public env flag in args, got: %s", argsStr)
		}
		if strings.Count(argsStr, "-e HOST_PEM") != 1 {
			t.Errorf("expected single name-only -e HOST_PEM in args, got: %s", argsStr)
		}
		if strings.Contains(argsStr, "-e FOO") {
			t.Errorf("overridden passthrough var FOO must not be passed as -e FOO: %s", argsStr)
		}
		if strings.Contains(argsStr, "super-secret-value-123") || strings.Contains(argsStr, "bar-secret-456") {
			t.Errorf("argv leaked secret value: %s", argsStr)
		}
	})

	t.Run("empty Env omits --env-file even with PublicEnv and PassthroughEnv", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName:  "test",
			ImageName:      "test:latest",
			HostPath:       "/path",
			WorkspacePath:  "/workspace",
			PassthroughEnv: []string{"HOST_PEM"},
			PublicEnv:      map[string]string{"MISE_TRUSTED_CONFIG_PATHS": "/workspace:/workspace/**"},
		})
		argsStr := strings.Join(args, " ")
		if strings.Contains(argsStr, "--env-file") {
			t.Errorf("unexpected --env-file when Env is empty: %s", argsStr)
		}
		if !strings.Contains(argsStr, "-e HOST_PEM") {
			t.Errorf("expected -e HOST_PEM in args, got: %s", argsStr)
		}
		if !strings.Contains(argsStr, "-e MISE_TRUSTED_CONFIG_PATHS=/workspace:/workspace/**") {
			t.Errorf("expected public env flag in args, got: %s", argsStr)
		}
	})

	t.Run("empty hostname omitted", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Hostname:      "",
		})

		argsStr := strings.Join(args, " ")
		if strings.Contains(argsStr, "--hostname") {
			t.Error("empty hostname should not produce --hostname flag")
		}
		if strings.Contains(argsStr, "--rm") {
			t.Error("Remove=false should not produce --rm flag")
		}
	})

	t.Run("remove flag and sorted labels", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test-ephemeral",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Remove:        true,
			Labels:        map[string]string{"b": "2", "a": "1"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "--rm") {
			t.Errorf("expected --rm in args, got: %s", argsStr)
		}
		if !strings.Contains(argsStr, "--label a=1") || !strings.Contains(argsStr, "--label b=2") {
			t.Errorf("expected labels in args, got: %s", argsStr)
		}
		if strings.Index(argsStr, "a=1") > strings.Index(argsStr, "b=2") {
			t.Errorf("expected sorted labels: a before b, got: %s", argsStr)
		}
	})

	t.Run("additional volume mounts emitted in sorted order", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test-mounts",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Mounts: []VolumeMount{
				{HostPath: "/home/u/.glovebox/state/opencode/.local/share/opencode", ContainerPath: "/home/dev/.local/share/opencode"},
				{HostPath: "/home/u/.glovebox/state/claude-code/.claude", ContainerPath: "/home/dev/.claude"},
			},
		})
		argsStr := strings.Join(args, " ")
		m1 := "-v /home/u/.glovebox/state/claude-code/.claude:/home/dev/.claude"
		m2 := "-v /home/u/.glovebox/state/opencode/.local/share/opencode:/home/dev/.local/share/opencode"
		if !strings.Contains(argsStr, m1) || !strings.Contains(argsStr, m2) {
			t.Errorf("expected both state mounts in args, got: %s", argsStr)
		}
		if strings.Index(argsStr, m1) > strings.Index(argsStr, m2) {
			t.Errorf("expected mounts sorted by ContainerPath: %s", argsStr)
		}
	})
}

func TestDockerRuntime_buildAttachArgs(t *testing.T) {
	rt := NewDocker(Stdio{})

	t.Run("with workspacePath and custom shell", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "/project", "/usr/bin/zsh")
		want := []string{"exec", "-it", "-w", "/project", "my-container", "/usr/bin/zsh"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Errorf("expected %v, got %v", want, args)
		}
	})

	t.Run("empty workspacePath omits -w", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "", "/usr/bin/zsh")
		want := []string{"exec", "-it", "my-container", "/usr/bin/zsh"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Errorf("expected %v, got %v", want, args)
		}
	})

	t.Run("empty shell defaults to /bin/sh", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "/project", "")
		want := []string{"exec", "-it", "-w", "/project", "my-container", "/bin/sh"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Errorf("expected %v, got %v", want, args)
		}
	})
}

func TestResolveAttachShell(t *testing.T) {
	t.Run("empty shell returns /bin/sh without calling probe", func(t *testing.T) {
		called := false
		got := resolveAttachShell("", func(string) bool {
			called = true
			return true
		})
		if got != "/bin/sh" {
			t.Errorf("expected '/bin/sh', got %q", got)
		}
		if called {
			t.Error("expected probe not to be called for empty shell")
		}
	})

	t.Run("/bin/sh returns /bin/sh without calling probe", func(t *testing.T) {
		called := false
		got := resolveAttachShell("/bin/sh", func(string) bool {
			called = true
			return false
		})
		if got != "/bin/sh" {
			t.Errorf("expected '/bin/sh', got %q", got)
		}
		if called {
			t.Error("expected probe not to be called for /bin/sh")
		}
	})

	t.Run("existing custom shell returns custom shell", func(t *testing.T) {
		var probed string
		got := resolveAttachShell("/usr/bin/zsh", func(s string) bool {
			probed = s
			return true
		})
		if got != "/usr/bin/zsh" {
			t.Errorf("expected '/usr/bin/zsh', got %q", got)
		}
		if probed != "/usr/bin/zsh" {
			t.Errorf("expected probe to receive '/usr/bin/zsh', got %q", probed)
		}
	})

	t.Run("missing custom shell falls back to /bin/sh", func(t *testing.T) {
		got := resolveAttachShell("/usr/bin/fish", func(string) bool {
			return false
		})
		if got != "/bin/sh" {
			t.Errorf("expected '/bin/sh', got %q", got)
		}
	})
}

func TestDockerRuntime_Capabilities(t *testing.T) {
	rt := NewDocker(Stdio{})
	caps := rt.Capabilities()

	if !caps.SupportsDiff {
		t.Error("Docker should support diff")
	}
	if !caps.SupportsCommit {
		t.Error("Docker should support commit")
	}
	if !caps.SupportsExport {
		t.Error("Docker should support export")
	}
}

func TestDockerRuntime_normalizeExitError(t *testing.T) {
	rt := NewDocker(Stdio{})

	t.Run("nil error passes through", func(t *testing.T) {
		if err := rt.normalizeExitError(nil); err != nil {
			t.Errorf("expected nil, got %v", err)
		}
	})
}

func TestDockerRuntime_parseContainerListOutput(t *testing.T) {
	t.Run("running and stopped containers", func(t *testing.T) {
		output := strings.Join([]string{
			"glovebox-app-12345678\tglovebox:base\trunning",
			"glovebox-web-87654321\tglovebox:web-87654321\texited",
			"glovebox-api-abcdef01\tglovebox:base\tRunning",
			"glovebox-paused-11111111\tglovebox:base\tpaused",
			"glovebox-created-22222222\tglovebox:base\tcreated",
		}, "\n") + "\n"

		got := parseContainerListOutput(output)
		want := []ContainerInfo{
			{Name: "glovebox-app-12345678", Image: "glovebox:base", Status: "running"},
			{Name: "glovebox-web-87654321", Image: "glovebox:web-87654321", Status: "stopped"},
			{Name: "glovebox-api-abcdef01", Image: "glovebox:base", Status: "running"},
			{Name: "glovebox-paused-11111111", Image: "glovebox:base", Status: "stopped"},
			{Name: "glovebox-created-22222222", Image: "glovebox:base", Status: "stopped"},
		}
		if len(got) != len(want) {
			t.Fatalf("parseContainerListOutput() len = %d, want %d: %+v", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("item[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("empty and blank lines", func(t *testing.T) {
		got := parseContainerListOutput("\n   \n")
		if len(got) != 0 {
			t.Errorf("expected empty slice, got %+v", got)
		}
	})

	t.Run("missing state defaults to stopped and malformed lines skipped", func(t *testing.T) {
		output := "malformed-line\nglovebox-legacy-1234\tglovebox:base\n"
		got := parseContainerListOutput(output)
		if len(got) != 1 {
			t.Fatalf("expected 1 container, got %+v", got)
		}
		want := ContainerInfo{Name: "glovebox-legacy-1234", Image: "glovebox:base", Status: "stopped"}
		if got[0] != want {
			t.Errorf("got %+v, want %+v", got[0], want)
		}
	})
}

func TestDockerRuntime_runArgs(t *testing.T) {
	t.Run("pseudo-TTY only when attached to a terminal", func(t *testing.T) {
		if got := dockerRunArgs(ttyFlag(true), RunConfig{ContainerName: "c", ImageName: "img:1"}); got[1] != "-it" {
			t.Errorf("at a terminal expected -it, got %q", got[1])
		}
		if got := dockerRunArgs(ttyFlag(false), RunConfig{ContainerName: "c", ImageName: "img:1"}); got[1] != "-i" {
			t.Errorf("without a terminal expected -i, got %q", got[1])
		}
		if TTYRequested(Stdio{}) {
			t.Error("Stdio{} should not be considered a terminal")
		}
	})

	t.Run("command argv follows the image verbatim", func(t *testing.T) {
		args := dockerRunArgs("-it", RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			Command:       []string{"claude", "-c", "Do the thing", "--verbose"},
		})
		want := []string{"claude", "-c", "Do the thing", "--verbose"}
		if len(args) < len(want) {
			t.Fatalf("argv missing from args: %v", args)
		}
		got := args[len(args)-len(want):]
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("argv[%d] = %q, want %q (full args: %v)", i, got[i], want[i], args)
			}
		}
		if args[len(args)-len(want)-1] != "img:1" {
			t.Errorf("argv should come directly after the image, got: %v", args)
		}
	})
}

func TestDockerRuntime_execArgs(t *testing.T) {
	t.Run("workspace path and tty flag", func(t *testing.T) {
		got := dockerExecArgs("-it", "glovebox-app-12345678", "/app", []string{"claude", "-c", "Do the thing"})
		want := []string{"exec", "-it", "-w", "/app", "glovebox-app-12345678", "claude", "-c", "Do the thing"}
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("no workspace path", func(t *testing.T) {
		got := dockerExecArgs("-i", "glovebox-app-12345678", "", []string{"ls", "-la"})
		want := []string{"exec", "-i", "glovebox-app-12345678", "ls", "-la"}
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("buildExecArgs follows the session's terminal state", func(t *testing.T) {
		got := NewDocker(Stdio{}).buildExecArgs("c", "/app", []string{"echo", "hi"})
		if got[1] != "-i" {
			t.Errorf("expected -i without a terminal, got %v", got)
		}
	})
}

func TestDockerRuntime_AsCommandRunner(t *testing.T) {
	if _, ok := AsCommandRunner(NewDocker(Stdio{})); !ok {
		t.Error("DockerRuntime should implement CommandRunner")
	}
}

// TestDockerRuntime_BuildImage_buildOutput covers Stdio.Build: the image-build log must not land
// on the stream a one-shot command's output is carried on, and must still reach Stdout when no
// Build stream was given (every non-command path, including a plain `glovebox build`).
func TestDockerRuntime_BuildImage_buildOutput(t *testing.T) {
	// Prints the build log on stdout and a CLI warning on stderr, like `docker build` does.
	buildCLI := `case "$1" in
  build) printf 'Sending build context\nStep 1/2 : FROM alpine\nSuccessfully tagged glovebox:base\n'; printf 'deprecation warning\n' >&2; exit 0;;
esac
exit 0`

	t.Run("the build log goes to Stdio.Build when one is given", func(t *testing.T) {
		withFakeCLIScript(t, "docker", buildCLI)

		var stdout, build, stderr bytes.Buffer
		err := NewDocker(Stdio{Stdout: &stdout, Stderr: &stderr, Build: fixedBuild(&build)}).
			BuildImage("/tmp/Dockerfile", "/ctx", "glovebox:base")
		if err != nil {
			t.Fatalf("BuildImage: %v", err)
		}

		if !strings.Contains(build.String(), "Step 1/2 : FROM alpine") {
			t.Errorf("Stdio.Build = %q, want the build log", build.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("Stdout = %q, want it free of the build log for the command's own output", stdout.String())
		}
		if !strings.Contains(stderr.String(), "deprecation warning") {
			t.Errorf("Stderr = %q, want the CLI's stderr", stderr.String())
		}
	})

	t.Run("the build log falls back to Stdout when Build is nil", func(t *testing.T) {
		withFakeCLIScript(t, "docker", buildCLI)

		var stdout, stderr bytes.Buffer
		if err := NewDocker(Stdio{Stdout: &stdout, Stderr: &stderr}).BuildImage("/tmp/Dockerfile", "/ctx", "glovebox:base"); err != nil {
			t.Fatalf("BuildImage: %v", err)
		}
		if !strings.Contains(stdout.String(), "Step 1/2 : FROM alpine") {
			t.Errorf("Stdout = %q, want the build log where it has always gone", stdout.String())
		}
		if !strings.Contains(stderr.String(), "deprecation warning") {
			t.Errorf("Stderr = %q, want the CLI's stderr", stderr.String())
		}
	})

	// Stdio.Build is for image builds only: container output still belongs on Stdout.
	t.Run("container output is never routed to Stdio.Build", func(t *testing.T) {
		withFakeCLIScript(t, "docker", `case "$1" in
  container) echo true; exit 0;;
  exec) printf 'command output\n'; exit 0;;
  run) printf 'init process output\n'; exit 0;;
esac
exit 0`)

		var stdout, build bytes.Buffer
		rt := NewDocker(Stdio{Stdout: &stdout, Stderr: &bytes.Buffer{}, Build: fixedBuild(&build)})

		if err := rt.ExecCommand("glovebox-app-12345678", "/app", []string{"make"}); err != nil {
			t.Fatalf("ExecCommand: %v", err)
		}
		if err := rt.RunInteractive(RunConfig{ContainerName: "c", ImageName: "img:1"}); err != nil {
			t.Fatalf("RunInteractive: %v", err)
		}

		got := stdout.String()
		if !strings.Contains(got, "command output") || !strings.Contains(got, "init process output") {
			t.Errorf("Stdout = %q, want the container's output", got)
		}
		if build.Len() != 0 {
			t.Errorf("Stdio.Build = %q, want it reserved for image builds", build.String())
		}
	})
}

func TestFormatEnvFile(t *testing.T) {
	t.Run("empty map returns nil", func(t *testing.T) {
		payload, err := formatEnvFile(nil, envFileOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if payload != nil {
			t.Errorf("expected nil payload, got %q", payload)
		}
	})

	t.Run("serializes sorted literal KEY=VALUE lines", func(t *testing.T) {
		payload, err := formatEnvFile(map[string]string{
			"K_SPACES": "hello world  ",
			"K_QUOTES": `"quoted" and 'single'`,
			"K_HASH":   "val # with hash",
			"K_EQ":     "a=b==c",
			"K_DOLLAR": "$HOME ${USER} $(id)",
			"K_EMPTY":  "",
		}, envFileOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := strings.Join([]string{
			"K_DOLLAR=$HOME ${USER} $(id)",
			"K_EMPTY=",
			"K_EQ=a=b==c",
			"K_HASH=val # with hash",
			`K_QUOTES="quoted" and 'single'`,
			"K_SPACES=hello world  ",
		}, "\n") + "\n"
		if string(payload) != want {
			t.Errorf("payload mismatch:\ngot:\n%q\nwant:\n%q", string(payload), want)
		}
	})

	t.Run("rejects newlines without echoing secret value", func(t *testing.T) {
		secret := "line1-SECRET-VAL\nline2-SECRET-VAL"
		_, err := formatEnvFile(map[string]string{"PEM_KEY": secret}, envFileOptions{})
		if err == nil {
			t.Fatal("expected error for newline in value")
		}
		if !strings.Contains(err.Error(), "PEM_KEY") || !strings.Contains(err.Error(), "newline") {
			t.Errorf("expected name-only newline error, got: %v", err)
		}
		if strings.Contains(err.Error(), "SECRET-VAL") {
			t.Errorf("error leaked secret value: %v", err)
		}

		_, errCR := formatEnvFile(map[string]string{"CR_KEY": "a\rSECRET-CR"}, envFileOptions{})
		if errCR == nil {
			t.Fatal("expected error for CR in value")
		}
		if strings.Contains(errCR.Error(), "SECRET-CR") {
			t.Errorf("error leaked secret value: %v", errCR)
		}
	})

	t.Run("rejects NUL byte without echoing secret value", func(t *testing.T) {
		_, err := formatEnvFile(map[string]string{"NUL_KEY": "abc\x00SECRET-NUL"}, envFileOptions{})
		if err == nil {
			t.Fatal("expected error for NUL byte in value")
		}
		if !strings.Contains(err.Error(), "NUL_KEY") {
			t.Errorf("expected variable name in error, got: %v", err)
		}
		if strings.Contains(err.Error(), "SECRET-NUL") {
			t.Errorf("error leaked secret value: %v", err)
		}
	})

	t.Run("rejects invalid UTF-8 without echoing secret bytes", func(t *testing.T) {
		_, err := formatEnvFile(map[string]string{"BAD_UTF8": "SEKRIT\xff\xfeTAIL"}, envFileOptions{})
		if err == nil {
			t.Fatal("expected error for invalid UTF-8 value")
		}
		if !strings.Contains(err.Error(), "BAD_UTF8") || !strings.Contains(err.Error(), "UTF-8") {
			t.Errorf("expected name-only UTF-8 error, got: %v", err)
		}
		if strings.Contains(err.Error(), "SEKRIT") || strings.Contains(err.Error(), "TAIL") {
			t.Errorf("error leaked secret value: %v", err)
		}
	})

	t.Run("enforces 64 KiB line limit with name-only error", func(t *testing.T) {
		// Exact max allowed: len("K") + 1 + 65533 == 65535 (< 65536)
		maxOK := strings.Repeat("a", maxEnvFileLineBytes-len("K")-2)
		if _, err := formatEnvFile(map[string]string{"K": maxOK}, envFileOptions{}); err != nil {
			t.Fatalf("expected 65535-byte line to succeed, got: %v", err)
		}

		// One byte over: len("BIG_VAR") + 1 + len(val) == 65536
		tooBig := "SEKRIT-PREFIX-" + strings.Repeat("A", maxEnvFileLineBytes)
		_, err := formatEnvFile(map[string]string{"BIG_VAR": tooBig}, envFileOptions{})
		if err == nil {
			t.Fatal("expected error for line >= 65536 bytes")
		}
		if !strings.Contains(err.Error(), "BIG_VAR") || !strings.Contains(err.Error(), "64 KiB") {
			t.Errorf("expected name-only 64 KiB error, got: %v", err)
		}
		if strings.Contains(err.Error(), "SEKRIT-PREFIX") {
			t.Errorf("error leaked secret value: %v", err)
		}
	})

	t.Run("Unicode newlines allowed for Docker and rejected for Apple without echoing value", func(t *testing.T) {
		cases := []struct {
			name string
			ch   string
		}{
			{"VT", "\v"},
			{"FF", "\f"},
			{"NEL", "\u0085"},
			{"LS", "\u2028"},
			{"PS", "\u2029"},
		}
		for _, tc := range cases {
			val := "SEKRIT-BEFORE" + tc.ch + "SEKRIT-AFTER"
			if _, err := formatEnvFile(map[string]string{"UNI_KEY": val}, envFileOptions{rejectUnicodeNewlines: false}); err != nil {
				t.Errorf("%s: Docker formatEnvFile should accept %q, got: %v", tc.name, tc.ch, err)
			}
			_, err := formatEnvFile(map[string]string{"UNI_KEY": val}, envFileOptions{rejectUnicodeNewlines: true})
			if err == nil {
				t.Errorf("%s: Apple formatEnvFile must reject %q", tc.name, tc.ch)
				continue
			}
			if !strings.Contains(err.Error(), "UNI_KEY") {
				t.Errorf("%s: expected variable name in error, got: %v", tc.name, err)
			}
			if strings.Contains(err.Error(), "SEKRIT") {
				t.Errorf("%s: error leaked secret value: %v", tc.name, err)
			}
		}
	})
}

func TestDockerRuntime_CreateDetached(t *testing.T) {
	// Ensure host environment does not already contain our sentinel variables.
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("LD_PRELOAD", "")
	t.Setenv("FOO", "")

	tmp := t.TempDir()
	capturedPayload := filepath.Join(tmp, "env-payload")
	capturedHostEnv := filepath.Join(tmp, "client-env")
	logPath := withFakeCLIScript(t, "docker", fmt.Sprintf(`
env_file=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--env-file" ]; then
    env_file="$arg"
    break
  fi
  prev="$arg"
done
if [ -n "$env_file" ]; then
  cat "$env_file" > %q
fi
printf 'DOCKER_HOST=%%s\nLD_PRELOAD=%%s\nFOO=%%s\n' "${DOCKER_HOST-}" "${LD_PRELOAD-}" "${FOO-}" > %q
exit 0`, capturedPayload, capturedHostEnv))

	rt := NewDocker(Stdio{})
	err := rt.CreateDetached(RunConfig{
		ContainerName: "glovebox-app-12345678",
		ImageName:     "glovebox:base",
		HostPath:      "/home/user/app",
		WorkspacePath: "/app",
		Hostname:      "glovebox",
		Env: map[string]string{
			"FOO":         "super-secret-bar",
			"DOCKER_HOST": "tcp://127.0.0.1:1",
			"LD_PRELOAD":  "/nonexistent/evil.so",
			"K_SPECIAL":   `hello "world" # not a comment $HOME a=b==c`,
			"K_EMPTY":     "",
		},
		Labels:  map[string]string{"glovebox.passthrough_env": "DOCKER_HOST,FOO,K_EMPTY,K_SPECIAL,LD_PRELOAD"},
		Command: []string{"should", "not", "run"},
	})
	if err != nil {
		t.Fatalf("CreateDetached: %v", err)
	}

	calls := fakeCLICalls(t, logPath)
	if len(calls) != 1 {
		t.Fatalf("expected exactly one docker call, got %q", calls)
	}
	call := calls[0]
	if !strings.HasPrefix(call, "create -it ") {
		t.Errorf("expected 'create -it ...' (a recorded TTY keeps the container alive when started detached), got: %s", call)
	}
	for _, want := range []string{
		"--name glovebox-app-12345678",
		"-v /home/user/app:/app",
		"-w /app",
		"--hostname glovebox",
		"--env-file " + envPipeFDPath,
		"--label glovebox.passthrough_env=DOCKER_HOST,FOO,K_EMPTY,K_SPECIAL,LD_PRELOAD",
		"glovebox:base",
	} {
		if !strings.Contains(call, want) {
			t.Errorf("expected %q in %q", want, call)
		}
	}
	for _, secret := range []string{"super-secret-bar", "tcp://127.0.0.1:1", "/nonexistent/evil.so"} {
		if strings.Contains(call, secret) {
			t.Errorf("CreateDetached argv must not contain secret value %q: %s", secret, call)
		}
	}
	if strings.Contains(call, "should not run") {
		t.Errorf("CreateDetached must not run a command; the container keeps the image's default process: %s", call)
	}

	// Host docker client process environment MUST remain unmodified.
	gotClientEnv, err := os.ReadFile(capturedHostEnv)
	if err != nil {
		t.Fatalf("reading captured client env: %v", err)
	}
	wantClientEnv := "DOCKER_HOST=\nLD_PRELOAD=\nFOO=\n"
	if string(gotClientEnv) != wantClientEnv {
		t.Errorf("docker client process env was polluted:\ngot:\n%s\nwant:\n%s", string(gotClientEnv), wantClientEnv)
	}

	// Resolved env vars must arrive byte-exact through --env-file /dev/fd/3.
	gotPayload, err := os.ReadFile(capturedPayload)
	if err != nil {
		t.Fatalf("reading captured --env-file payload: %v", err)
	}
	wantPayload := strings.Join([]string{
		"DOCKER_HOST=tcp://127.0.0.1:1",
		"FOO=super-secret-bar",
		"K_EMPTY=",
		`K_SPECIAL=hello "world" # not a comment $HOME a=b==c`,
		"LD_PRELOAD=/nonexistent/evil.so",
	}, "\n") + "\n"
	if string(gotPayload) != wantPayload {
		t.Errorf("--env-file payload mismatch:\ngot:\n%q\nwant:\n%q", string(gotPayload), wantPayload)
	}
}

func TestDockerRuntime_RunInteractive_envFilePipe(t *testing.T) {
	t.Run("passes values via --env-file pipe without polluting host client env", func(t *testing.T) {
		t.Setenv("DOCKER_HOST", "")
		t.Setenv("LD_PRELOAD", "")
		t.Setenv("API_SECRET", "")

		tmp := t.TempDir()
		capturedPayload := filepath.Join(tmp, "env-payload")
		capturedHostEnv := filepath.Join(tmp, "client-env")
		logPath := withFakeCLIScript(t, "docker", fmt.Sprintf(`
env_file=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--env-file" ]; then
    env_file="$arg"
    break
  fi
  prev="$arg"
done
if [ -n "$env_file" ]; then
  cat "$env_file" > %q
fi
printf 'DOCKER_HOST=%%s\nLD_PRELOAD=%%s\nAPI_SECRET=%%s\n' "${DOCKER_HOST-}" "${LD_PRELOAD-}" "${API_SECRET-}" > %q
exit 0`, capturedPayload, capturedHostEnv))

		err := NewDocker(Stdio{}).RunInteractive(RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			HostPath:      "/p",
			WorkspacePath: "/p",
			Env: map[string]string{
				"API_SECRET":  "docker-secret-999",
				"DOCKER_HOST": "tcp://127.0.0.1:1",
				"LD_PRELOAD":  "/nonexistent/evil.so",
				// Three 48 KiB values (~144 KiB total) exceed the 64 KiB OS pipe buffer
				// while each individual line stays below Docker's 64 KiB line limit.
				"LARGE_1": strings.Repeat("x", 48*1024),
				"LARGE_2": strings.Repeat("y", 48*1024),
				"LARGE_3": strings.Repeat("z", 48*1024),
			},
		})
		if err != nil {
			t.Fatalf("RunInteractive: %v", err)
		}

		calls := fakeCLICalls(t, logPath)
		if len(calls) != 1 {
			t.Fatalf("expected 1 docker call, got %q", calls)
		}
		if !strings.Contains(calls[0], "--env-file "+envPipeFDPath) {
			t.Errorf("expected --env-file %s in argv, got: %s", envPipeFDPath, calls[0])
		}
		if strings.Contains(calls[0], "docker-secret-999") || strings.Contains(calls[0], "/nonexistent/evil.so") {
			t.Errorf("docker argv leaked secret value: %s", calls[0])
		}

		gotClientEnv, err := os.ReadFile(capturedHostEnv)
		if err != nil {
			t.Fatalf("reading captured client env: %v", err)
		}
		if string(gotClientEnv) != "DOCKER_HOST=\nLD_PRELOAD=\nAPI_SECRET=\n" {
			t.Errorf("docker client env polluted: %q", string(gotClientEnv))
		}

		gotPayload, err := os.ReadFile(capturedPayload)
		if err != nil {
			t.Fatalf("reading captured payload: %v", err)
		}
		if !strings.Contains(string(gotPayload), "API_SECRET=docker-secret-999\n") ||
			!strings.Contains(string(gotPayload), "DOCKER_HOST=tcp://127.0.0.1:1\n") ||
			!strings.Contains(string(gotPayload), "LD_PRELOAD=/nonexistent/evil.so\n") ||
			!strings.Contains(string(gotPayload), "LARGE_1="+strings.Repeat("x", 48*1024)+"\n") ||
			!strings.Contains(string(gotPayload), "LARGE_2="+strings.Repeat("y", 48*1024)+"\n") ||
			!strings.Contains(string(gotPayload), "LARGE_3="+strings.Repeat("z", 48*1024)+"\n") {
			t.Errorf("payload missing expected entries (len=%d)", len(gotPayload))
		}
	})

	t.Run("multi-line host passthrough inherits from unmodified host env while file override beats same-named host var", func(t *testing.T) {
		pem := "-----BEGIN PRIVATE KEY-----\nline1\nline2\n-----END PRIVATE KEY-----"
		t.Setenv("PT_PEM", pem)
		t.Setenv("SHARED_KEY", "host-value")

		tmp := t.TempDir()
		capturedPayload := filepath.Join(tmp, "env-payload")
		capturedPT := filepath.Join(tmp, "pt-val")
		logPath := withFakeCLIScript(t, "docker", fmt.Sprintf(`
env_file=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--env-file" ]; then
    env_file="$arg"
    break
  fi
  prev="$arg"
done
if [ -n "$env_file" ]; then
  cat "$env_file" > %q
fi
printf '%%s' "${PT_PEM-}" > %q
exit 0`, capturedPayload, capturedPT))

		err := NewDocker(Stdio{}).RunInteractive(RunConfig{
			ContainerName:  "c",
			ImageName:      "img:1",
			HostPath:       "/p",
			WorkspacePath:  "/p",
			Env:            map[string]string{"SHARED_KEY": "file-beats-host"},
			PassthroughEnv: []string{"PT_PEM", "SHARED_KEY"},
		})
		if err != nil {
			t.Fatalf("RunInteractive: %v", err)
		}

		calls := fakeCLICalls(t, logPath)
		if len(calls) != 1 {
			t.Fatalf("expected 1 docker call, got %q", calls)
		}
		if !strings.Contains(calls[0], "-e PT_PEM") {
			t.Errorf("expected name-only -e PT_PEM in argv, got: %s", calls[0])
		}
		if strings.Contains(calls[0], "-e SHARED_KEY") {
			t.Errorf("overridden SHARED_KEY must not be passed as -e SHARED_KEY: %s", calls[0])
		}
		if strings.Contains(calls[0], "BEGIN PRIVATE KEY") || strings.Contains(calls[0], "file-beats-host") {
			t.Errorf("argv leaked secret value: %s", calls[0])
		}

		gotPT, err := os.ReadFile(capturedPT)
		if err != nil || string(gotPT) != pem {
			t.Errorf("host PT_PEM = (%q, %v), want %q", string(gotPT), err, pem)
		}
		gotPayload, err := os.ReadFile(capturedPayload)
		if err != nil || string(gotPayload) != "SHARED_KEY=file-beats-host\n" {
			t.Errorf("--env-file payload = (%q, %v), want %q", string(gotPayload), err, "SHARED_KEY=file-beats-host\n")
		}
	})

	t.Run("wrapper leaving background child holding fd 3 does not stall after CLI exits", func(t *testing.T) {
		withFakeCLIScript(t, "docker", "(sleep 5 >/dev/null 2>&1 &); exit 7")

		start := time.Now()
		err := NewDocker(Stdio{}).RunInteractive(RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			Command:       []string{"true"},
			Env: map[string]string{
				"BIG_1": strings.Repeat("a", 48*1024),
				"BIG_2": strings.Repeat("b", 48*1024),
				"BIG_3": strings.Repeat("c", 48*1024),
			},
		})
		elapsed := time.Since(start)
		var status *CommandExitError
		if !errors.As(err, &status) || status.Code != 7 {
			t.Fatalf("expected CommandExitError{7}, got %v", err)
		}
		if elapsed >= 2*time.Second {
			t.Errorf("RunInteractive stalled for %v waiting on background child holding fd 3", elapsed)
		}
	})

	t.Run("rejects newline values before invoking docker", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "docker", "exit 0")
		err := NewDocker(Stdio{}).RunInteractive(RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			Env:           map[string]string{"BAD_KEY": "first\nSECRET-LINE2"},
		})
		if err == nil {
			t.Fatal("expected error for newline value")
		}
		if !strings.Contains(err.Error(), "BAD_KEY") {
			t.Errorf("expected variable name in error, got: %v", err)
		}
		if strings.Contains(err.Error(), "SECRET-LINE2") {
			t.Errorf("error leaked secret value: %v", err)
		}
		if _, statErr := os.Stat(logPath); !os.IsNotExist(statErr) {
			t.Errorf("docker should not have been invoked, got calls: %v", fakeCLICalls(t, logPath))
		}
	})
}

// TestDockerRuntime_CreateDetachedInterrupted documents the one window the interrupt guard does
// not cover: `docker create` never starts a container, so being interrupted while creating leaves
// a created-but-never-started container, and stopping is not asked for. That container is safe to
// leave - a later `glovebox run` reuses it - and a container Glovebox never started is never
// stopped.
func TestDockerRuntime_CreateDetachedInterrupted(t *testing.T) {
	logPath := withFakeCLIScript(t, "docker", `case "$1" in
  create) touch "$FAKE_CLI_LOG.created"; sleep 2; exit 0;;
  container)
    if [ "$2" = stop ]; then printf 'stop-called\n' >> "$FAKE_CLI_LOG"; fi
    echo false
    exit 0;;
esac
exit 0`)
	catchSignalForTest(t, syscall.SIGTERM)

	done := make(chan error, 1)
	go func() {
		done <- NewDocker(Stdio{}).CreateDetached(RunConfig{
			ContainerName: "glovebox-app-12345678",
			ImageName:     "glovebox:base",
			HostPath:      "/home/user/app",
			WorkspacePath: "/app",
		})
	}()

	waitForFakeCLILog(t, logPath, "create -it ")
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("sending SIGTERM: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("CreateDetached: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("CreateDetached never returned: %q", fakeCLICalls(t, logPath))
	}

	for _, call := range fakeCLICalls(t, logPath) {
		if strings.Contains(call, "stop") {
			t.Errorf("CreateDetached stopped a container it never started: %q", call)
		}
	}
}

func TestDockerRuntime_ExecCommand(t *testing.T) {
	running := `case "$1" in
  container) echo true; exit 0;;
  exec) exit 7;;
esac
exit 0`

	t.Run("running container is exec'd into and left running", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "docker", running)

		err := NewDocker(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make", "test"})

		var status *CommandExitError
		if !errors.As(err, &status) {
			t.Fatalf("expected CommandExitError, got %v", err)
		}
		if status.Code != 7 {
			t.Errorf("Code = %d, want 7", status.Code)
		}
		if !strings.Contains(status.Error(), `"make" "test"`) {
			t.Errorf("error should name the command: %v", status)
		}

		calls := fakeCLICalls(t, logPath)
		want := []string{
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
			"exec -i -w /app glovebox-app-12345678 make test",
		}
		if len(calls) != len(want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
		for i := range want {
			if calls[i] != want[i] {
				t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
			}
		}
	})

	// A fake daemon that tracks whether the container is running, like Docker does: a stopped
	// container only becomes running when it is started, and detaches again on stop.
	stopped := `state="$FAKE_CLI_LOG.state"
case "$1" in
  container)
    if [ "$2" = inspect ]; then
      if [ -f "$state" ]; then echo true; else echo false; fi
    elif [ "$2" = stop ]; then
      rm -f "$state"
    fi
    exit 0;;
  start)
    touch "$state"
    exit 0;;
  exec) exit 0;;
esac
exit 0`

	t.Run("stopped container is started detached and stopped again", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "docker", stopped)

		if err := NewDocker(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"ls", "-la"}); err != nil {
			t.Fatalf("ExecCommand: %v", err)
		}

		calls := fakeCLICalls(t, logPath)
		want := []string{
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
			"start glovebox-app-12345678",
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
			"exec -i -w /app glovebox-app-12345678 ls -la",
			"container stop -t 1 glovebox-app-12345678",
		}
		if len(calls) != len(want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
		for i := range want {
			if calls[i] != want[i] {
				t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
			}
		}
	})

	t.Run("container that dies on detached start is reported", func(t *testing.T) {
		withFakeCLIScript(t, "docker", `case "$1" in
  container) echo false; exit 0;;
  start) exit 0;;
esac
exit 0`)

		err := NewDocker(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make"})
		if !errors.Is(err, ErrContainerNotRunnable) {
			t.Errorf("expected ErrContainerNotRunnable, got %v", err)
		}
	})

	t.Run("command failure is a status, not a runtime error", func(t *testing.T) {
		withFakeCLIScript(t, "docker", `case "$1" in
  container) echo true; exit 0;;
  exec) exit 127;;
esac
exit 0`)

		err := NewDocker(Stdio{}).ExecCommand("c", "/app", []string{"no-such-tool"})
		var status *CommandExitError
		if !errors.As(err, &status) {
			t.Fatalf("expected CommandExitError, got %v", err)
		}
		if status.Code != 127 {
			t.Errorf("Code = %d, want 127", status.Code)
		}
	})

	t.Run("exit 125 from an exec is the command's own status", func(t *testing.T) {
		withFakeCLIScript(t, "docker", `case "$1" in
  container) echo true; exit 0;;
  exec) exit 125;;
esac
exit 0`)

		// Unlike `docker run`, `docker exec` has already accepted the container, so a non-zero
		// exit can only be the command's: 125 must be mirrored, not reported as a CLI failure.
		err := NewDocker(Stdio{}).ExecCommand("c", "/app", []string{"make"})
		var status *CommandExitError
		if !errors.As(err, &status) {
			t.Fatalf("expected CommandExitError{125}, got %v", err)
		}
		if status.Code != 125 {
			t.Errorf("Code = %d, want 125", status.Code)
		}
		if !strings.Contains(status.Error(), `"make"`) {
			t.Errorf("error should name the command: %v", status)
		}
	})

	// An interrupted Glovebox must not leave a container it started for the command running with
	// the command still alive inside it.
	interrupted := `state="$FAKE_CLI_LOG.state"
exec_running="$FAKE_CLI_LOG.exec-running"
case "$1" in
  container)
    if [ "$2" = inspect ]; then
      if [ -f "$state" ]; then echo true; else echo false; fi
    elif [ "$2" = stop ]; then
      # Give the exec a moment to mark itself as running, so this call can report whether the
      # stop really happened while the command was still in flight.
      i=0
      while [ ! -f "$exec_running" ] && [ $i -lt 20 ]; do sleep 0.1; i=$((i+1)); done
      if [ -f "$exec_running" ]; then printf 'stopped-while-exec-running\n' >> "$FAKE_CLI_LOG"; fi
      rm -f "$state"
    fi
    exit 0;;
  start) touch "$state"; exit 0;;
  exec) touch "$exec_running"; sleep 2; rm -f "$exec_running"; exit 0;;
esac
exit 0`

	// The interrupt guard covers the whole start -> exec -> stop window, including the moment when
	// `docker start` is still in flight: the container Glovebox was bringing up must go down again.
	interruptedStart := `state="$FAKE_CLI_LOG.state"
start_running="$FAKE_CLI_LOG.start-running"
stop_requested="$FAKE_CLI_LOG.stop-requested"
case "$1" in
  container)
    if [ "$2" = inspect ]; then
      if [ -f "$state" ]; then echo true; else echo false; fi
    elif [ "$2" = stop ]; then
      # Let the start mark itself as in flight first, so this call can report whether the stop
      # really arrived while it was running.
      i=0
      while [ ! -f "$start_running" ] && [ $i -lt 40 ]; do sleep 0.05; i=$((i+1)); done
      if [ -f "$start_running" ]; then printf 'stopped-while-start-running\n' >> "$FAKE_CLI_LOG"; fi
      touch "$stop_requested"
      rm -f "$state"
    fi
    exit 0;;
  start)
    # A start that is stopped half way through, like docker start on a container that is being
    # brought down again: it gives up once the stop has been asked for, and leaves no state.
    touch "$start_running"
    i=0
    while [ ! -f "$stop_requested" ] && [ $i -lt 60 ]; do sleep 0.1; i=$((i+1)); done
    rm -f "$start_running"
    if [ -f "$stop_requested" ]; then exit 1; fi
    touch "$state"
    exit 0;;
  exec) exit 0;;
esac
exit 0`

	t.Run("an interrupt while the container is starting still stops it exactly once", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "docker", interruptedStart)
		catchSignalForTest(t, syscall.SIGTERM)

		done := make(chan error, 1)
		go func() {
			done <- NewDocker(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make"})
		}()

		// Interrupt while `docker start` is in flight, before the command has even been exec'd.
		waitForFakeCLILog(t, logPath, "start glovebox-app-12345678")
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("sending SIGTERM: %v", err)
		}

		select {
		case err := <-done:
			var status *CommandExitError
			if !errors.As(err, &status) {
				t.Fatalf("ExecCommand after an interrupt during the start = %v, want a CommandExitError", err)
			}
			if status.Code != 128+int(syscall.SIGTERM) {
				t.Errorf("exit status = %d, want %d", status.Code, 128+int(syscall.SIGTERM))
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("ExecCommand never returned after the container was stopped: %q", fakeCLICalls(t, logPath))
		}

		calls := fakeCLICalls(t, logPath)
		want := []string{
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
			"start glovebox-app-12345678",
			// The container is stopped exactly once, and the command is never exec'd into.
			"container stop -t 1 glovebox-app-12345678",
			// Recorded by the fake CLI: the stop arrived while the start was still running.
			"stopped-while-start-running",
		}
		if len(calls) != len(want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
		for i := range want {
			if calls[i] != want[i] {
				t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
			}
		}
	})

	// The same window seen the other way round, which is what a real daemon does: it serializes the
	// stop after the start it was waiting for, so `docker start` reports success and the container
	// is already down by the time ExecCommand looks at it. That is an interrupted run, not a
	// container whose init process exited on its own.
	t.Run("an interrupt whose stop lands during the start is not a not-runnable container", func(t *testing.T) {
		serializedStart := `state="$FAKE_CLI_LOG.state"
start_running="$FAKE_CLI_LOG.start-running"
stop_requested="$FAKE_CLI_LOG.stop-requested"
case "$1" in
  container)
    if [ "$2" = inspect ]; then
      if [ -f "$state" ]; then echo true; else echo false; fi
    elif [ "$2" = stop ]; then
      # Let the start mark itself as in flight first, so this call can report whether the stop
      # really arrived while it was running.
      i=0
      while [ ! -f "$start_running" ] && [ $i -lt 40 ]; do sleep 0.05; i=$((i+1)); done
      if [ -f "$start_running" ]; then printf 'stopped-while-start-running\n' >> "$FAKE_CLI_LOG"; fi
      touch "$stop_requested"
      rm -f "$state"
    fi
    exit 0;;
  start)
    # The container comes up and the start call finishes; the guard's stop, serialized after it,
    # takes it back down before ExecCommand inspects it again.
    touch "$state"; touch "$start_running"
    i=0
    while [ ! -f "$stop_requested" ] && [ $i -lt 60 ]; do sleep 0.1; i=$((i+1)); done
    rm -f "$start_running"
    exit 0;;
  exec) exit 0;;
esac
exit 0`

		logPath := withFakeCLIScript(t, "docker", serializedStart)
		catchSignalForTest(t, syscall.SIGTERM)

		done := make(chan error, 1)
		go func() {
			done <- NewDocker(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make"})
		}()

		waitForFakeCLILog(t, logPath, "start glovebox-app-12345678")
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("sending SIGTERM: %v", err)
		}

		select {
		case err := <-done:
			if errors.Is(err, ErrContainerNotRunnable) {
				t.Fatalf("an interrupted start was reported as a container that cannot run: %v", err)
			}
			var status *CommandExitError
			if !errors.As(err, &status) {
				t.Fatalf("ExecCommand after an interrupt during the start = %v, want a CommandExitError", err)
			}
			if status.Code != 128+int(syscall.SIGTERM) {
				t.Errorf("exit status = %d, want %d", status.Code, 128+int(syscall.SIGTERM))
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("ExecCommand never returned after the container was stopped: %q", fakeCLICalls(t, logPath))
		}

		calls := fakeCLICalls(t, logPath)
		want := []string{
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
			"start glovebox-app-12345678",
			"container stop -t 1 glovebox-app-12345678",
			"stopped-while-start-running",
			// The inspect that finds the container already stopped. No exec is ever attempted.
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
		}
		if len(calls) != len(want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
		for i := range want {
			if calls[i] != want[i] {
				t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
			}
		}
	})

	// The same window for a brand-new container: CreateDetached creates it, ExecCommand starts it,
	// and an interrupt in that start must still stop the container. A container CreateDetached only
	// ever created (never started) is left in place for a later `glovebox run` to reuse.
	t.Run("an interrupt during the start of a freshly created container stops it", func(t *testing.T) {
		createAndStart := strings.Replace(interruptedStart, "  exec) exit 0;;",
			"  create) touch \"$FAKE_CLI_LOG.created\"; exit 0;;\n  exec) exit 0;;", 1)
		logPath := withFakeCLIScript(t, "docker", createAndStart)
		catchSignalForTest(t, syscall.SIGTERM)

		rt := NewDocker(Stdio{})
		if err := rt.CreateDetached(RunConfig{
			ContainerName: "glovebox-app-12345678",
			ImageName:     "glovebox:base",
			HostPath:      "/home/user/app",
			WorkspacePath: "/app",
		}); err != nil {
			t.Fatalf("CreateDetached: %v", err)
		}

		done := make(chan error, 1)
		go func() {
			done <- rt.ExecCommand("glovebox-app-12345678", "/app", []string{"make"})
		}()

		waitForFakeCLILog(t, logPath, "start glovebox-app-12345678")
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("sending SIGTERM: %v", err)
		}

		select {
		case err := <-done:
			var status *CommandExitError
			if !errors.As(err, &status) {
				t.Fatalf("ExecCommand after an interrupt during the start = %v, want a CommandExitError", err)
			}
			if status.Code != 128+int(syscall.SIGTERM) {
				t.Errorf("exit status = %d, want %d", status.Code, 128+int(syscall.SIGTERM))
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("ExecCommand never returned after the container was stopped: %q", fakeCLICalls(t, logPath))
		}

		calls := fakeCLICalls(t, logPath)
		if len(calls) < 4 || calls[0] != "create -it --name glovebox-app-12345678 -v /home/user/app:/app -w /app glovebox:base" {
			t.Fatalf("calls = %q, want the created container to be started and stopped", calls)
		}
		stops := 0
		for _, call := range calls {
			if strings.HasPrefix(call, "container stop -t 1 ") {
				stops++
			}
		}
		if stops != 1 {
			t.Errorf("container stop calls = %d, want exactly 1: %q", stops, calls)
		}
	})

	t.Run("an interrupted exec still stops the container it started", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "docker", interrupted)
		catchSignalForTest(t, syscall.SIGTERM)

		done := make(chan error, 1)
		go func() {
			done <- NewDocker(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make"})
		}()

		// Interrupt Glovebox while the command is running, the way Ctrl-C or a CI timeout does.
		waitForFakeCLILog(t, logPath, "exec -i -w /app glovebox-app-12345678 make")
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("sending SIGTERM: %v", err)
		}

		select {
		case err := <-done:
			// Glovebox stopped the command, so it reports the interrupt (128 + SIGTERM) rather
			// than the status of the exec session it tore down.
			var status *CommandExitError
			if !errors.As(err, &status) {
				t.Fatalf("ExecCommand after the interrupt = %v, want a CommandExitError", err)
			}
			if status.Code != 128+int(syscall.SIGTERM) {
				t.Errorf("exit status after the interrupt = %d, want %d", status.Code, 128+int(syscall.SIGTERM))
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("ExecCommand never returned after the container was stopped: %q", fakeCLICalls(t, logPath))
		}

		calls := fakeCLICalls(t, logPath)
		want := []string{
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
			"start glovebox-app-12345678",
			"container inspect -f {{.State.Running}} glovebox-app-12345678",
			"exec -i -w /app glovebox-app-12345678 make",
			"container stop -t 1 glovebox-app-12345678",
			// Recorded by the fake CLI itself: the container was stopped while the exec was still
			// running, and only once.
			"stopped-while-exec-running",
		}
		if len(calls) != len(want) {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
		for i := range want {
			if calls[i] != want[i] {
				t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
			}
		}
	})
}

// catchSignalForTest keeps a signal the test sends to its own process from killing the test
// binary, without stopping the code under test from receiving it: Go delivers a signal to every
// channel subscribed to it.
func catchSignalForTest(t *testing.T, sig os.Signal) {
	t.Helper()

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sig)
	t.Cleanup(func() { signal.Stop(ch) })
}

func TestStopOnSignal(t *testing.T) {
	t.Run("interrupting Glovebox runs the stop function", func(t *testing.T) {
		stopped := make(chan struct{}, 1)
		cancel, interrupted := stopOnSignal(func(sig os.Signal) { stopped <- struct{}{} })
		defer cancel()

		catchSignalForTest(t, syscall.SIGTERM)
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatalf("sending SIGTERM: %v", err)
		}

		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Fatal("the stop function was not called after SIGTERM")
		}
		if got := interrupted(); got != syscall.SIGTERM {
			t.Errorf("interrupted() = %v, want SIGTERM", got)
		}
	})

	t.Run("cancel is safe to call twice", func(t *testing.T) {
		cancel, notInterrupted := stopOnSignal(func(os.Signal) { t.Error("stop should not run without an interrupt") })
		cancel()
		cancel()
		if got := notInterrupted(); got != nil {
			t.Errorf("interrupted() = %v, want nil", got)
		}
	})
}

// TestStopOnSignalCancelReleasesTheSignal re-runs itself in a child process: the child registers
// stopOnSignal, cancels it, and is then sent a SIGTERM that nothing is listening for. The signal's
// default disposition must still apply (the child dies) instead of a leaked handler swallowing it.
func TestStopOnSignalCancelReleasesTheSignal(t *testing.T) {
	const childEnv = "GLOVEBOX_STOP_ON_SIGNAL_CHILD"

	if os.Getenv(childEnv) != "" {
		// Child. Reaching the print below means the cancelled handler swallowed the signal.
		cancel, _ := stopOnSignal(func(os.Signal) {})
		cancel()
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			fmt.Fprintf(os.Stderr, "child: sending SIGTERM: %v\n", err)
			os.Exit(2)
		}
		time.Sleep(3 * time.Second)
		fmt.Println("swallowed-the-signal")
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestStopOnSignalCancelReleasesTheSignal$")
	cmd.Env = append(os.Environ(), childEnv+"=1")
	out, err := cmd.CombinedOutput()
	if bytes.Contains(out, []byte("swallowed-the-signal")) {
		t.Errorf("the cancelled handler swallowed the next SIGTERM: %s", out)
	}
	if err == nil {
		t.Errorf("the child survived a SIGTERM nothing was listening for: %s", out)
	}
}

func TestDockerRuntime_RunInteractive_commandStatus(t *testing.T) {
	withFakeCLIScript(t, "docker", "exit 3")

	t.Run("one-shot command reports its exit status", func(t *testing.T) {
		err := NewDocker(Stdio{}).RunInteractive(RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			Command:       []string{"make", "test"},
		})
		var status *CommandExitError
		if !errors.As(err, &status) {
			t.Fatalf("expected CommandExitError, got %v", err)
		}
		if status.Code != 3 {
			t.Errorf("Code = %d, want 3", status.Code)
		}
		if !strings.Contains(status.Error(), `"make" "test"`) {
			t.Errorf("error should quote the command argv: %v", status)
		}
	})

	t.Run("interactive run keeps its existing exit handling", func(t *testing.T) {
		if err := NewDocker(Stdio{}).RunInteractive(RunConfig{ContainerName: "c", ImageName: "img:1"}); err != nil {
			t.Errorf("expected the interactive path to keep normalizing exit codes, got %v", err)
		}
	})

	t.Run("the CLI's own failures are not the command's status", func(t *testing.T) {
		withFakeCLIScript(t, "docker", "echo 'docker: Error response from daemon: No such image: img:1' >&2; exit 125")

		err := NewDocker(Stdio{}).RunInteractive(RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			Command:       []string{"make", "test"},
		})
		var status *CommandExitError
		if errors.As(err, &status) {
			t.Errorf("exit 125 is the CLI's own failure and must not look like a command status: %v", err)
		}
		if err == nil {
			t.Error("expected an error")
		}
	})
}

// TestDockerRuntime_CommandLifecycle exercises create/start/exec/stop against a live Docker
// daemon, including the two behaviors the fake CLI cannot prove: a TTY-enabled container stays
// alive when started detached, and `docker exec` stops parsing its own flags at the container
// name so the command's options reach the container. Opt-in because it needs a daemon:
//
//	GLOVEBOX_TEST_DOCKER=1 go test ./internal/runtime/ -run CommandLifecycle
func TestDockerRuntime_CommandLifecycle(t *testing.T) {
	if os.Getenv("GLOVEBOX_TEST_DOCKER") == "" {
		t.Skip("set GLOVEBOX_TEST_DOCKER=1 to run against a live Docker daemon")
	}

	image := os.Getenv("GLOVEBOX_TEST_DOCKER_IMAGE")
	if image == "" {
		image = "alpine:3.20"
	}
	name := fmt.Sprintf("glovebox-test-%d", os.Getpid())
	hostDir := t.TempDir()

	rt := NewDocker(Stdio{})
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", name).Run()
	})

	cfg := RunConfig{
		ContainerName: name,
		ImageName:     image,
		HostPath:      hostDir,
		WorkspacePath: "/app",
		Hostname:      "glovebox",
		Env:           map[string]string{"GLOVEBOX_TEST": "yes"},
	}
	if err := rt.CreateDetached(cfg); err != nil {
		t.Fatalf("CreateDetached: %v", err)
	}

	// A quoted argument with spaces and the command's own flags must survive intact, and the
	// workspace/env from creation must be in effect.
	var out bytes.Buffer
	rtOut := NewDocker(Stdio{Stdout: &out, Stderr: &out})
	if err := rtOut.ExecCommand(name, "/app", []string{"/bin/sh", "-c", `printf '%s|%s|%s\n' "$PWD" "$GLOVEBOX_TEST" "a b"`}); err != nil {
		t.Fatalf("ExecCommand on the created container: %v: %s", err, out.String())
	}
	if got := strings.TrimSpace(out.String()); got != "/app|yes|a b" {
		t.Errorf("container defaults = %q, want \"/app|yes|a b\"", got)
	}
	if rt.ContainerRunning(name) {
		t.Error("ExecCommand should leave a container it started stopped")
	}

	out.Reset()
	// With `sh -c script arg0 arg1`, arg0 becomes $0 and arg1 becomes $1: printing both proves the
	// argv reached the container intact - "one two" is a single argument, and nothing re-split or
	// re-quoted it.
	if err := rtOut.ExecCommand(name, "/app", []string{"/bin/sh", "-c", `printf 'n=%s zero=%s one=%s\n' "$#" "$0" "$1"`, "one two", "three"}); err != nil {
		t.Fatalf("ExecCommand: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != "n=1 zero=one two one=three" {
		t.Errorf("argv arrived as %q, want \"n=1 zero=one two one=three\"", got)
	}

	// Starting again and running a failing command reports the command's status.
	err := rt.ExecCommand(name, "/app", []string{"/bin/sh", "-c", "exit 9"})
	var status *CommandExitError
	if !errors.As(err, &status) {
		t.Fatalf("expected CommandExitError, got %v", err)
	}
	if status.Code != 9 {
		t.Errorf("Code = %d, want 9", status.Code)
	}

	// A command that does not exist in the container reports the container's 127 status.
	err = rt.ExecCommand(name, "/app", []string{"/no/such/tool"})
	if !errors.As(err, &status) || status.Code != 127 {
		t.Errorf("expected CommandExitError{127}, got %v", err)
	}

	// 125 is reserved by `docker run` for the CLI's own failures, but `docker exec` can only exit
	// non-zero because of the process it started, so a command exiting 125 keeps 125.
	err = rt.ExecCommand(name, "/app", []string{"/bin/sh", "-c", "exit 125"})
	if !errors.As(err, &status) || status.Code != 125 {
		t.Errorf("expected CommandExitError{125}, got %v", err)
	}
}

// TestDockerRuntime_CommandLifecycleInterruptedStart reproduces an interrupted one-shot command
// against a live Docker daemon - the `glovebox run -- sleep 20` killed on the way in - and asserts
// the container Glovebox started for it does not outlive Glovebox. Opt-in like
// TestDockerRuntime_CommandLifecycle:
//
//	GLOVEBOX_TEST_DOCKER=1 go test ./internal/runtime/ -run CommandLifecycle
func TestDockerRuntime_CommandLifecycleInterruptedStart(t *testing.T) {
	if os.Getenv("GLOVEBOX_TEST_DOCKER") == "" {
		t.Skip("set GLOVEBOX_TEST_DOCKER=1 to run against a live Docker daemon")
	}

	image := os.Getenv("GLOVEBOX_TEST_DOCKER_IMAGE")
	if image == "" {
		image = "alpine:3.20"
	}
	name := fmt.Sprintf("glovebox-test-int-%d", os.Getpid())
	hostDir := t.TempDir()

	rt := NewDocker(Stdio{})
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", name).Run()
	})

	if err := rt.CreateDetached(RunConfig{
		ContainerName: name,
		ImageName:     image,
		HostPath:      hostDir,
		WorkspacePath: "/app",
	}); err != nil {
		t.Fatalf("CreateDetached: %v", err)
	}

	catchSignalForTest(t, syscall.SIGTERM)

	done := make(chan error, 1)
	go func() {
		done <- rt.ExecCommand(name, "/app", []string{"/bin/sh", "-c", "sleep 20"})
	}()

	// Interrupt while the container is still being brought up for the command, the way Ctrl-C or a
	// CI timeout lands on a run.
	time.Sleep(250 * time.Millisecond)
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("sending SIGTERM: %v", err)
	}

	select {
	case err := <-done:
		var status *CommandExitError
		if !errors.As(err, &status) {
			t.Fatalf("ExecCommand after the interrupt = %v, want a CommandExitError", err)
		}
		if status.Code != 128+int(syscall.SIGTERM) {
			t.Errorf("exit status = %d, want %d", status.Code, 128+int(syscall.SIGTERM))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("ExecCommand never returned after the interrupt")
	}

	// A container Glovebox started for the command must not outlive it.
	deadline := time.Now().Add(15 * time.Second)
	for rt.ContainerRunning(name) {
		if time.Now().After(deadline) {
			t.Fatalf("the container Glovebox started for the command was left running")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// fdReportingBuildCLI builds a fake runtime CLI snippet whose build subcommand reports, on its own
// stdout, what kind of descriptor os/exec actually handed it: `readlink /proc/self/fd/1` prints the
// destination file's own path for a real file, and `pipe:[...]` when exec had to create a pipe because
// the writer it was given was not an *os.File. The report must not use command substitution - a `$(...)`
// would run readlink in a subshell whose stdout is a pipe, which is not what is being measured.
func fdReportingBuildCLI(extraCases ...string) string {
	snippet := "case \"$1\" in\n"
	for _, c := range extraCases {
		snippet += c + "\n"
	}
	return snippet + "  build) readlink /proc/self/fd/1; exit 0;;\nesac\nexit 0"
}

// openTestStream creates a real file a runtime can be given as a stream, and readFileStream reads back
// what a child wrote into it.
func openTestStream(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatalf("creating %s: %v", name, err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func readFileStream(t *testing.T, f *os.File) string {
	t.Helper()
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatalf("reading %s: %v", f.Name(), err)
	}
	return strings.TrimSpace(string(data))
}

// TestDockerRuntime_BuildImage_ExecGetsARealFile pins the property Stdio.Build was made a function for.
// os/exec gives a child a pipe for any stdout that is not an *os.File, so a wrapper writer - even a
// transparent one that only forwards bytes - would take `docker build` off the terminal: no TTY for a
// builder that writes progress to stdout (Docker's legacy builder, and possibly Apple's `container
// build`), and its stdout copied in a goroutine, so it can arrive after stderr instead of before it.
// Whatever buildOutput resolves to has to reach exec as itself.
func TestDockerRuntime_BuildImage_ExecGetsARealFile(t *testing.T) {
	cases := []struct {
		name     string
		useBuild bool
		stdio    func(stdout, build *os.File) Stdio
	}{
		{
			name:  "with no Build, the build writes to Stdout itself",
			stdio: func(stdout, build *os.File) Stdio { return Stdio{Stdout: stdout, Stderr: os.Stderr} },
		},
		{
			name:     "with a Build, the build writes to the file Build resolves to",
			useBuild: true,
			stdio: func(stdout, build *os.File) Stdio {
				return Stdio{Stdout: stdout, Stderr: os.Stderr, Build: func() io.Writer { return build }}
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			withFakeCLIScript(t, "docker", fdReportingBuildCLI())
			stdout := openTestStream(t, "stdout.log")
			build := openTestStream(t, "build.log")
			target, other := stdout, build
			if tc.useBuild {
				target, other = build, stdout
			}

			if err := NewDocker(tc.stdio(stdout, build)).BuildImage("/tmp/Dockerfile", "/ctx", "glovebox:fd-test"); err != nil {
				t.Fatalf("BuildImage: %v", err)
			}

			report := readFileStream(t, target)
			if report != target.Name() {
				t.Errorf("the container CLI's stdout was %q, want %q: os/exec keeps the builder on its own stream only when it is handed an *os.File", report, target.Name())
			}
			if got := readFileStream(t, other); got != "" {
				t.Errorf("the stream this build was not supposed to write to received %q", got)
			}
		})
	}
}
