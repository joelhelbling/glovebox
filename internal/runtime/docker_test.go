package runtime

import (
	"errors"
	"strings"
	"testing"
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

	t.Run("env vars", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Env:           map[string]string{"API_KEY": "secret", "FOO": "bar"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "-e API_KEY=secret") {
			t.Error("expected API_KEY env var in args")
		}
		if !strings.Contains(argsStr, "-e FOO=bar") {
			t.Error("expected FOO env var in args")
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
