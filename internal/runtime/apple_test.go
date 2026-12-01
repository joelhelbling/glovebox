package runtime

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppleRuntime_IDAndName(t *testing.T) {
	rt := NewApple(Stdio{})
	if rt.ID() != "apple" {
		t.Errorf("expected 'apple', got %q", rt.ID())
	}
	if rt.Name() != "Apple Containers" {
		t.Errorf("expected 'Apple Containers', got %q", rt.Name())
	}
}

func TestAppleRuntime_parseImageDigest(t *testing.T) {
	tests := []struct {
		name       string
		output     string
		want       string
		wantErr    bool
		wantNotFnd bool
	}{
		{
			name: "CLI 1.7.1 configuration.descriptor.digest",
			output: `[{
				"configuration": {"descriptor": {"digest": "sha256:6e01a9d9f1d8"}},
				"id": "6e01a9d9f1d8"
			}]`,
			want: "sha256:6e01a9d9f1d8",
		},
		{
			name:   "legacy index.digest",
			output: `[{"index": {"digest": "sha256:legacy123"}}]`,
			want:   "sha256:legacy123",
		},
		{
			name:   "id fallback without sha256 prefix",
			output: `[{"id": "abcdef123456"}]`,
			want:   "sha256:abcdef123456",
		},
		{
			name:   "id fallback with sha256 prefix",
			output: `[{"id": "sha256:abcdef123456"}]`,
			want:   "sha256:abcdef123456",
		},
		{
			name:       "empty array returns ErrImageNotFound",
			output:     `[]`,
			wantErr:    true,
			wantNotFnd: true,
		},
		{
			name:    "missing digest fields returns error",
			output:  `[{}]`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseImageDigest([]byte(tt.output), "glovebox:base")
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (digest=%q)", got)
				}
				if tt.wantNotFnd && !errors.Is(err, ErrImageNotFound) {
					t.Errorf("expected ErrImageNotFound, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("parseImageDigest() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAppleRuntime_isAppleImageNotFound(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{"CLI 1.7.1 image inspect failure", appleImageMissingMsg, true},
		{"CLI 1.7.1 lowercase", "image not found: glovebox:missing", true},
		{"CLI 1.7.1 uppercase", "Error: IMAGE NOT FOUND: glovebox:missing", true},
		{"container missing is not an image failure", appleContainerMissingMsg, false},
		{"unrelated not found failure", unrelatedNotFoundMsgs[0], false},
		{"daemon unreachable", "Error: connection refused", false},
		{"empty output", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAppleImageNotFound(tt.output); got != tt.want {
				t.Errorf("isAppleImageNotFound(%q) = %v, want %v", tt.output, got, tt.want)
			}
		})
	}
}

func TestAppleRuntime_isAppleContainerNotFound(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{"CLI 1.7.1 container inspect failure", appleContainerMissingMsg, true},
		{"CLI 1.7.1 lowercase", "container not found: glovebox-nope-000", true},
		{"CLI 1.7.1 uppercase", "Error: CONTAINER NOT FOUND: glovebox-nope-000", true},
		{"image missing is not a container failure", appleImageMissingMsg, false},
		{"container lookup wording from other subcommands", "container with ID abc123 not found", false},
		{"unrelated not found failure", unrelatedNotFoundMsgs[4], false},
		{"daemon unreachable", "Error: connection refused", false},
		{"empty output", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAppleContainerNotFound(tt.output); got != tt.want {
				t.Errorf("isAppleContainerNotFound(%q) = %v, want %v", tt.output, got, tt.want)
			}
		})
	}
}

// TestAppleRuntime_GetImageDigest_notFoundMatching exercises the classifier through the CLI
// boundary: only an image-not-found message may become ErrImageNotFound (which callers act on
// by building), every other failure must surface as an error.
func TestAppleRuntime_GetImageDigest_notFoundMatching(t *testing.T) {
	t.Run("real CLI not found message maps to ErrImageNotFound", func(t *testing.T) {
		withFakeCLI(t, "container", "", appleImageMissingMsg, 1)
		got, err := NewApple(Stdio{}).GetImageDigest("glovebox:base")
		if !errors.Is(err, ErrImageNotFound) {
			t.Errorf("expected ErrImageNotFound, got %v", err)
		}
		if got != "" {
			t.Errorf("expected empty digest, got %q", got)
		}
	})

	t.Run("message on stdout maps to ErrImageNotFound", func(t *testing.T) {
		withFakeCLI(t, "container", appleImageMissingMsg, "", 1)
		if _, err := NewApple(Stdio{}).GetImageDigest("glovebox:base"); !errors.Is(err, ErrImageNotFound) {
			t.Errorf("expected ErrImageNotFound, got %v", err)
		}
	})

	t.Run("missing container CLI is an error, not a missing image", func(t *testing.T) {
		withoutCLI(t)
		_, err := NewApple(Stdio{}).GetImageDigest("glovebox:base")
		if err == nil {
			t.Fatal("expected an error, got nil")
		}
		if errors.Is(err, ErrImageNotFound) {
			t.Errorf("a missing CLI must not report ErrImageNotFound: %v", err)
		}
	})

	for _, msg := range unrelatedNotFoundMsgs {
		t.Run("unrelated failure is returned as an error: "+msg, func(t *testing.T) {
			withFakeCLI(t, "container", "", msg, 1)
			_, err := NewApple(Stdio{}).GetImageDigest("glovebox:base")
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			if errors.Is(err, ErrImageNotFound) {
				t.Errorf("must not report ErrImageNotFound for %q", msg)
			}
			if !strings.Contains(err.Error(), msg) {
				t.Errorf("expected CLI message in error, got %v", err)
			}
		})
	}
}

// TestAppleRuntime_InspectContainer_notFoundMatching exercises the container classifier
// through the CLI boundary: only a container-not-found message may report Exists:false with
// no error (callers then create the container); any other failure must be returned.
func TestAppleRuntime_InspectContainer_notFoundMatching(t *testing.T) {
	t.Run("real CLI not found message reports missing container", func(t *testing.T) {
		withFakeCLI(t, "container", "", appleContainerMissingMsg, 1)
		st, err := NewApple(Stdio{}).InspectContainer("glovebox-nope-000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st == nil || st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})

	t.Run("older CLI exiting 0 with empty array reports missing container", func(t *testing.T) {
		withFakeCLI(t, "container", "[]", "", 0)
		st, err := NewApple(Stdio{}).InspectContainer("glovebox-nope-000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st == nil || st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})

	t.Run("message on stdout reports missing container", func(t *testing.T) {
		withFakeCLI(t, "container", appleContainerMissingMsg, "", 1)
		st, err := NewApple(Stdio{}).InspectContainer("glovebox-nope-000")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st == nil || st.Exists {
			t.Errorf("expected Exists=false, got %+v", st)
		}
	})

	t.Run("missing container CLI is an error, not a missing container", func(t *testing.T) {
		withoutCLI(t)
		st, err := NewApple(Stdio{}).InspectContainer("glovebox-nope-000")
		if err == nil {
			t.Fatalf("expected an error, got nil (state=%+v)", st)
		}
		if errors.Is(err, ErrImageNotFound) {
			t.Errorf("unexpected ErrImageNotFound: %v", err)
		}
		if st != nil {
			t.Errorf("expected no container state, got %+v", st)
		}
	})

	for _, msg := range append(append([]string{}, unrelatedNotFoundMsgs...), appleImageMissingMsg) {
		t.Run("unrelated failure is returned as an error: "+msg, func(t *testing.T) {
			withFakeCLI(t, "container", "", msg, 1)
			st, err := NewApple(Stdio{}).InspectContainer("glovebox-nope-000")
			if err == nil {
				t.Fatalf("expected an error, got nil (state=%+v)", st)
			}
			if st != nil {
				t.Errorf("expected no container state for a failed inspect, got %+v", st)
			}
			if !strings.Contains(err.Error(), msg) {
				t.Errorf("expected CLI message in error, got %v", err)
			}
		})
	}
}

func TestAppleRuntime_parseAppleContainerInspect(t *testing.T) {
	t.Run("CLI 1.7.1 object status with digest env and labels", func(t *testing.T) {
		raw := `[{
			"status": {"state": "running"},
			"configuration": {
				"image": {"descriptor": {"digest": "sha256:6e01a9d9"}},
				"initProcess": {"environment": ["FOO=bar=baz", "SHELL=/usr/bin/fish", "INVALID"]},
				"labels": {"glovebox.passthrough_env": "FOO"}
			}
		}]`
		st, err := parseAppleContainerInspect([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Exists || !st.Running {
			t.Errorf("expected Exists=true, Running=true, got %+v", st)
		}
		if st.ImageDigest != "sha256:6e01a9d9" {
			t.Errorf("ImageDigest = %q, want sha256:6e01a9d9", st.ImageDigest)
		}
		if st.Env["FOO"] != "bar=baz" || st.Env["SHELL"] != "/usr/bin/fish" {
			t.Errorf("unexpected Env: %+v", st.Env)
		}
		if st.Labels[PassthroughEnvLabel] != "FOO" {
			t.Errorf("unexpected Labels: %+v", st.Labels)
		}
	})

	t.Run("legacy string status stopped with nil labels", func(t *testing.T) {
		raw := `[{"status": "stopped", "configuration": {"image": {"descriptor": {"digest": "sha256:abc"}}}}]`
		st, err := parseAppleContainerInspect([]byte(raw))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !st.Exists || st.Running {
			t.Errorf("expected Exists=true, Running=false, got %+v", st)
		}
		if st.Labels == nil {
			t.Error("expected non-nil Labels map")
		}
	})

	t.Run("empty array returns Exists false", func(t *testing.T) {
		st, err := parseAppleContainerInspect([]byte(`[]`))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if st.Exists {
			t.Errorf("expected Exists=false for empty array, got %+v", st)
		}
	})
}

func TestAppleRuntime_buildRunArgs(t *testing.T) {
	rt := NewApple(Stdio{})

	t.Run("basic args without hostname", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "my-container",
			ImageName:     "my-image:latest",
			HostPath:      "/home/user/project",
			WorkspacePath: "/project",
			Hostname:      "glovebox", // should be ignored
		})

		argsStr := strings.Join(args, " ")
		// An interactive run always gets a pseudo-TTY, whether Glovebox is at a terminal or not.
		for _, want := range []string{
			"run", "-it",
			"--name my-container",
			"-v /home/user/project:/project",
			"-w /project",
		} {
			if !strings.Contains(argsStr, want) {
				t.Errorf("expected %q in args, got: %s", want, argsStr)
			}
		}

		// --hostname should NOT appear (Apple Containers uses --name for hostname)
		if strings.Contains(argsStr, "--hostname") {
			t.Error("Apple Containers should not use --hostname flag")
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
		// Stdio{} is not a terminal, so `container run` must not be given a -t it would refuse.
		if args[1] != "-i" {
			t.Errorf("expected -i for a command run without a terminal, got %v", args)
		}
	})

	t.Run("env vars pass via --env-file pipe, passthrough via name-only -e, public via -e KEY=VALUE", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName:  "test",
			ImageName:      "test:latest",
			HostPath:       "/path",
			WorkspacePath:  "/workspace",
			Env:            map[string]string{"ZZZ": "secret-last-999", "AAA": "secret-first-111"},
			PassthroughEnv: []string{"HOST_PEM", "AAA"}, // AAA overridden by Env
			PublicEnv:      map[string]string{"MISE_TRUSTED_CONFIG_PATHS": "/workspace:/workspace/**"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "--env-file "+envPipeFDPath) {
			t.Errorf("expected --env-file %s in args, got: %s", envPipeFDPath, argsStr)
		}
		if !strings.Contains(argsStr, "-e HOST_PEM") {
			t.Errorf("expected name-only -e HOST_PEM in args, got: %s", argsStr)
		}
		if strings.Contains(argsStr, "-e AAA") {
			t.Errorf("overridden passthrough var AAA must not be passed as -e AAA: %s", argsStr)
		}
		if !strings.Contains(argsStr, "-e MISE_TRUSTED_CONFIG_PATHS=/workspace:/workspace/**") {
			t.Errorf("expected public env flag in args, got: %s", argsStr)
		}
		if strings.Contains(argsStr, "secret-first-111") || strings.Contains(argsStr, "secret-last-999") {
			t.Errorf("argv leaked secret value: %s", argsStr)
		}
	})

	t.Run("remove flag and sorted labels", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test-ephemeral",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Remove:        true,
			Labels:        map[string]string{"z.key": "2", "a.key": "1"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "--rm") {
			t.Errorf("expected --rm in args, got: %s", argsStr)
		}
		if !strings.Contains(argsStr, "--label a.key=1") || !strings.Contains(argsStr, "--label z.key=2") {
			t.Errorf("expected sorted --label flags, got: %s", argsStr)
		}
		if strings.Index(argsStr, "a.key=1") > strings.Index(argsStr, "z.key=2") {
			t.Errorf("expected a.key before z.key, got: %s", argsStr)
		}
	})

	t.Run("additional volume mounts emitted in sorted order", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test-mounts",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Mounts: []VolumeMount{
				{HostPath: "/Users/u/.glovebox/state/gemini-cli/.gemini", ContainerPath: "/home/dev/.gemini"},
				{HostPath: "/Users/u/.glovebox/state/claude-code/.claude", ContainerPath: "/home/dev/.claude"},
			},
		})
		argsStr := strings.Join(args, " ")
		m1 := "-v /Users/u/.glovebox/state/claude-code/.claude:/home/dev/.claude"
		m2 := "-v /Users/u/.glovebox/state/gemini-cli/.gemini:/home/dev/.gemini"
		if !strings.Contains(argsStr, m1) || !strings.Contains(argsStr, m2) {
			t.Errorf("expected both state mounts in args, got: %s", argsStr)
		}
		if strings.Index(argsStr, m1) > strings.Index(argsStr, m2) {
			t.Errorf("expected mounts sorted by ContainerPath: %s", argsStr)
		}
	})
}

func TestAppleRuntime_buildAttachArgs(t *testing.T) {
	rt := NewApple(Stdio{})

	t.Run("with workspacePath and custom shell", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "/project", "/usr/bin/fish")
		want := []string{"exec", "-it", "-w", "/project", "my-container", "/usr/bin/fish"}
		if strings.Join(args, " ") != strings.Join(want, " ") {
			t.Errorf("expected %v, got %v", want, args)
		}
	})

	t.Run("empty workspacePath omits -w", func(t *testing.T) {
		args := rt.buildAttachArgs("my-container", "", "/usr/bin/fish")
		want := []string{"exec", "-it", "my-container", "/usr/bin/fish"}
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

func TestAppleRuntime_Capabilities(t *testing.T) {
	rt := NewApple(Stdio{})
	caps := rt.Capabilities()

	if caps.SupportsDiff {
		t.Error("Apple Containers should not support diff")
	}
	if caps.SupportsCommit {
		t.Error("Apple Containers should not support commit")
	}
	if !caps.SupportsExport {
		t.Error("Apple Containers should support export")
	}
}

func TestAppleRuntime_Diff_returnsErrNotSupported(t *testing.T) {
	rt := NewApple(Stdio{})
	_, err := rt.Diff("any-container")
	if err != ErrNotSupported {
		t.Errorf("expected ErrNotSupported, got %v", err)
	}
}

func TestAppleRuntime_Commit_returnsErrNotSupported(t *testing.T) {
	rt := NewApple(Stdio{})
	err := rt.Commit("any-container", "any-image")
	if err != ErrNotSupported {
		t.Errorf("expected ErrNotSupported, got %v", err)
	}
}

func TestAppleRuntime_normalizeExitError(t *testing.T) {
	rt := NewApple(Stdio{})

	t.Run("nil error passes through", func(t *testing.T) {
		if err := rt.normalizeExitError(nil); err != nil {
			t.Errorf("expected nil, got %v", err)
		}
	})
}

func TestAppleRuntime_parseContainerRunning(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   bool
	}{
		{
			name:   "object form running",
			output: `[{"status": {"state": "running", "pid": 1234}}]`,
			want:   true,
		},
		{
			name:   "object form stopped",
			output: `[{"status": {"state": "stopped"}}]`,
			want:   false,
		},
		{
			name:   "string form running",
			output: `[{"status": "running"}]`,
			want:   true,
		},
		{
			name:   "string form stopped",
			output: `[{"status": "stopped"}]`,
			want:   false,
		},
		{
			name:   "empty array",
			output: `[]`,
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseContainerRunning([]byte(tt.output))
			if got != tt.want {
				t.Errorf("parseContainerRunning(%s) = %v, want %v", tt.output, got, tt.want)
			}
		})
	}
}

func TestMatchesFilter(t *testing.T) {
	tests := []struct {
		name   string
		image  string
		filter string
		want   bool
	}{
		{"empty filter matches all", "anything:latest", "", true},
		{"exact match", "glovebox:base", "glovebox:base", true},
		{"name-only matches with tag", "glovebox:base", "glovebox", true},
		{"glob prefix match", "glovebox:base", "glovebox*", true},
		{"glob prefix no match", "other:latest", "glovebox*", false},
		{"no match", "other:latest", "glovebox", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := matchesFilter(tt.image, tt.filter)
			if got != tt.want {
				t.Errorf("matchesFilter(%q, %q) = %v, want %v", tt.image, tt.filter, got, tt.want)
			}
		})
	}
}

func TestAppleRuntime_parseContainerListJSON(t *testing.T) {
	raw := `[
		{
			"status": {"state": "running"},
			"configuration": {
				"id": "glovebox-app-12345678",
				"image": {"reference": "docker.io/library/glovebox:base"}
			}
		},
		{
			"status": {"state": "stopped"},
			"configuration": {
				"id": "glovebox-web-87654321",
				"image": {"reference": "docker.io/library/glovebox:web-87654321"}
			}
		},
		{
			"status": "running",
			"configuration": {
				"id": "glovebox-legacy-run",
				"image": {"reference": "glovebox:legacy"}
			}
		},
		{
			"status": "stopped",
			"configuration": {
				"id": "other-container",
				"image": {"reference": "docker.io/library/ubuntu:latest"}
			}
		}
	]`

	t.Run("all=true with no filter returns all with normalized images", func(t *testing.T) {
		got, err := parseContainerListJSON([]byte(raw), "", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []ContainerInfo{
			{Name: "glovebox-app-12345678", Image: "glovebox:base", Status: "running"},
			{Name: "glovebox-web-87654321", Image: "glovebox:web-87654321", Status: "stopped"},
			{Name: "glovebox-legacy-run", Image: "glovebox:legacy", Status: "running"},
			{Name: "other-container", Image: "ubuntu:latest", Status: "stopped"},
		}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d: %+v", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("item[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("all=false excludes stopped containers", func(t *testing.T) {
		got, err := parseContainerListJSON([]byte(raw), "", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []ContainerInfo{
			{Name: "glovebox-app-12345678", Image: "glovebox:base", Status: "running"},
			{Name: "glovebox-legacy-run", Image: "glovebox:legacy", Status: "running"},
		}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d: %+v", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("item[%d] = %+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("filterName filters by container name", func(t *testing.T) {
		got, err := parseContainerListJSON([]byte(raw), "glovebox-", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("expected 3 glovebox containers, got %d: %+v", len(got), got)
		}
		for _, c := range got {
			if !strings.HasPrefix(c.Name, "glovebox-") {
				t.Errorf("unexpected container %+v", c)
			}
		}
	})

	t.Run("empty array returns empty slice", func(t *testing.T) {
		got, err := parseContainerListJSON([]byte(`[]`), "", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("expected empty slice, got %+v", got)
		}
	})

	t.Run("invalid JSON returns error", func(t *testing.T) {
		if _, err := parseContainerListJSON([]byte(`not-json`), "", true); err == nil {
			t.Error("expected error for invalid JSON")
		}
	})
}

func TestAppleRuntime_parseImageListJSON(t *testing.T) {
	raw := `[
		{"configuration": {"name": "docker.io/library/glovebox:base"}},
		{"configuration": {"name": "docker.io/library/glovebox:app-12345678"}},
		{"reference": "docker.io/library/glovebox:legacy"},
		{"configuration": {"name": "docker.io/library/ubuntu:24.04"}},
		{"configuration": {"name": "ghcr.io/apple/containerization/vminit:0.29.0"}}
	]`

	t.Run("filters glovebox images across 1.x and legacy schemas", func(t *testing.T) {
		got, err := parseImageListJSON([]byte(raw), "glovebox:*")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"glovebox:base", "glovebox:app-12345678", "glovebox:legacy"}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d: %v", len(got), len(want), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("empty filter returns all normalized images", func(t *testing.T) {
		got, err := parseImageListJSON([]byte(raw), "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 5 {
			t.Fatalf("expected 5 images, got %d: %v", len(got), got)
		}
	})

	t.Run("invalid JSON returns error", func(t *testing.T) {
		if _, err := parseImageListJSON([]byte(`{bad`), "glovebox:*"); err == nil {
			t.Error("expected error for invalid JSON")
		}
	})
}

func TestAppleRuntime_runArgs(t *testing.T) {
	t.Run("pseudo-TTY only when attached to a terminal", func(t *testing.T) {
		if got := appleRunArgs(ttyFlag(true), RunConfig{ContainerName: "c", ImageName: "img:1"}); got[1] != "-it" {
			t.Errorf("at a terminal expected -it, got %q", got[1])
		}
		if got := appleRunArgs(ttyFlag(false), RunConfig{ContainerName: "c", ImageName: "img:1"}); got[1] != "-i" {
			t.Errorf("without a terminal expected -i, got %q", got[1])
		}
	})

	t.Run("command argv follows the image verbatim", func(t *testing.T) {
		args := appleRunArgs("-it", RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			Command:       []string{"claude", "-c", "Do the thing", "--verbose"},
		})
		want := []string{"claude", "-c", "Do the thing", "--verbose"}
		got := args[len(args)-len(want):]
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("argv = %q, want %q (full args: %v)", got, want, args)
		}
		if args[len(args)-len(want)-1] != "img:1" {
			t.Errorf("argv should come directly after the image, got: %v", args)
		}
	})
}

func TestAppleRuntime_execArgs(t *testing.T) {
	got := appleExecArgs("-it", "glovebox-app-12345678", "/app", []string{"claude", "-c", "Do the thing"})
	want := []string{"exec", "-it", "-w", "/app", "glovebox-app-12345678", "claude", "-c", "Do the thing"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("got %q, want %q", got, want)
	}

	// `container exec` captures everything after the container id verbatim, so a literal `--`
	// would be passed to the command instead of terminating option parsing.
	got = appleExecArgs("-i", "c", "", []string{"ls", "--", "-la"})
	want = []string{"exec", "-i", "c", "ls", "--", "-la"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestAppleRuntime_BuildImage_buildOutput covers Stdio.Build in the Apple runtime as well: the
// build log goes to Build when one is given, and to Stdout when it is not.
func TestAppleRuntime_BuildImage_buildOutput(t *testing.T) {
	// `container build` needs the builder up first, which is what ensureBuilder checks.
	buildCLI := `case "$1" in
  builder) exit 0;;
  build) printf 'Building image glovebox:base\nstep 1/2\n'; printf 'builder warning\n' >&2; exit 0;;
esac
exit 0`

	t.Run("the build log goes to Stdio.Build when one is given", func(t *testing.T) {
		withFakeCLIScript(t, "container", buildCLI)

		var stdout, build, stderr bytes.Buffer
		err := NewApple(Stdio{Stdout: &stdout, Stderr: &stderr, Build: fixedBuild(&build)}).
			BuildImage("/tmp/Dockerfile", "/ctx", "glovebox:base")
		if err != nil {
			t.Fatalf("BuildImage: %v", err)
		}

		if !strings.Contains(build.String(), "step 1/2") {
			t.Errorf("Stdio.Build = %q, want the build log", build.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("Stdout = %q, want it free of the build log for the command's own output", stdout.String())
		}
		if !strings.Contains(stderr.String(), "builder warning") {
			t.Errorf("Stderr = %q, want the CLI's stderr", stderr.String())
		}
	})

	t.Run("the build log falls back to Stdout when Build is nil", func(t *testing.T) {
		withFakeCLIScript(t, "container", buildCLI)

		var stdout, stderr bytes.Buffer
		if err := NewApple(Stdio{Stdout: &stdout, Stderr: &stderr}).BuildImage("/tmp/Dockerfile", "/ctx", "glovebox:base"); err != nil {
			t.Fatalf("BuildImage: %v", err)
		}
		if !strings.Contains(stdout.String(), "step 1/2") {
			t.Errorf("Stdout = %q, want the build log where it has always gone", stdout.String())
		}
	})

	// Stdio.Build is for image builds only: container output still belongs on Stdout.
	t.Run("container output is never routed to Stdio.Build", func(t *testing.T) {
		withFakeCLIScript(t, "container", `case "$1" in
  inspect) echo '[{"status": {"state": "running"}}]'; exit 0;;
  exec) printf 'command output\n'; exit 0;;
  run) printf 'init process output\n'; exit 0;;
esac
exit 0`)

		var stdout, build bytes.Buffer
		rt := NewApple(Stdio{Stdout: &stdout, Stderr: &bytes.Buffer{}, Build: fixedBuild(&build)})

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

func TestAppleRuntime_AsCommandRunner(t *testing.T) {
	if _, ok := AsCommandRunner(NewApple(Stdio{})); !ok {
		t.Error("AppleRuntime should implement CommandRunner")
	}
}

func TestAppleRuntime_CreateDetached(t *testing.T) {
	err := NewApple(Stdio{}).CreateDetached(RunConfig{ContainerName: "c", ImageName: "img:1"})
	if !errors.Is(err, ErrNotSupported) {
		t.Errorf("expected ErrNotSupported, got %v", err)
	}
}

func TestAppleRuntime_ExecCommand(t *testing.T) {
	t.Run("running container is exec'd into", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "container", `case "$1" in
  inspect) echo '[{"status": {"state": "running"}}]'; exit 0;;
  exec) exit 7;;
esac
exit 0`)

		err := NewApple(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make", "test"})

		var status *CommandExitError
		if !errors.As(err, &status) {
			t.Fatalf("expected CommandExitError, got %v", err)
		}
		if status.Code != 7 {
			t.Errorf("Code = %d, want 7", status.Code)
		}

		calls := fakeCLICalls(t, logPath)
		want := []string{
			"inspect glovebox-app-12345678",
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

	t.Run("stopped container cannot host a one-shot command", func(t *testing.T) {
		withFakeCLIScript(t, "container", `case "$1" in
  inspect) echo '[]'; exit 0;;
esac
exit 0`)

		err := NewApple(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make"})
		if !errors.Is(err, ErrContainerNotRunnable) {
			t.Errorf("expected ErrContainerNotRunnable, got %v", err)
		}
	})

	t.Run("exit 125 from an exec is the command's own status", func(t *testing.T) {
		withFakeCLIScript(t, "container", `case "$1" in
  inspect) echo '[{"status": {"state": "running"}}]'; exit 0;;
  exec) exit 125;;
esac
exit 0`)

		// Unlike `container run`, `container exec` can only exit non-zero because of the process it
		// started, so 125 must be mirrored, not reported as a CLI failure.
		err := NewApple(Stdio{}).ExecCommand("glovebox-app-12345678", "/app", []string{"make"})
		var status *CommandExitError
		if !errors.As(err, &status) {
			t.Fatalf("expected CommandExitError{125}, got %v", err)
		}
		if status.Code != 125 {
			t.Errorf("Code = %d, want 125", status.Code)
		}
	})
}

func TestAppleRuntime_RunInteractive_commandStatus(t *testing.T) {
	t.Run("one-shot command reports its exit status", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "container", "exit 3")

		err := NewApple(Stdio{}).RunInteractive(RunConfig{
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

		calls := fakeCLICalls(t, logPath)
		if len(calls) != 1 {
			t.Fatalf("calls = %q, want one 'container run' call", calls)
		}
		if !strings.HasPrefix(calls[0], "run -i ") {
			t.Errorf("expected 'run -i ...' without a terminal, got: %s", calls[0])
		}
		if !strings.HasSuffix(calls[0], "img:1 make test") {
			t.Errorf("the command should be the container's init process args, got: %s", calls[0])
		}
	})

	t.Run("interactive run keeps its existing exit handling", func(t *testing.T) {
		logPath := withFakeCLIScript(t, "container", "exit 3")

		if err := NewApple(Stdio{}).RunInteractive(RunConfig{ContainerName: "c", ImageName: "img:1"}); err != nil {
			t.Errorf("expected the interactive path to keep normalizing exit codes, got %v", err)
		}

		calls := fakeCLICalls(t, logPath)
		if len(calls) != 1 || !strings.HasSuffix(calls[0], "img:1") {
			t.Errorf("an interactive run should not append a command, got: %q", calls)
		}
	})

	t.Run("the CLI's own failures are not the command's status", func(t *testing.T) {
		withFakeCLIScript(t, "container", "echo 'Error: image not found: img:1' >&2; exit 125")

		// `container run` reserves 125 for its own failures, unlike `container exec`.
		err := NewApple(Stdio{}).RunInteractive(RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			Command:       []string{"make", "test"},
		})
		var status *CommandExitError
		if errors.As(err, &status) {
			t.Errorf("exit 125 from run is the CLI's own failure and must not look like a command status: %v", err)
		}
		if err == nil {
			t.Error("expected an error")
		}
	})

	t.Run("env values pass via --env-file pipe without polluting host client env, and multi-line passthrough inherits from host", func(t *testing.T) {
		pem := "-----BEGIN PRIVATE KEY-----\nline1\nline2\n-----END PRIVATE KEY-----"
		t.Setenv("DYLD_INSERT_LIBRARIES", "")
		t.Setenv("LD_PRELOAD", "")
		t.Setenv("API_SECRET", "")
		t.Setenv("PT_PEM", pem)

		tmp := t.TempDir()
		capturedPayload := filepath.Join(tmp, "env-payload")
		capturedHostEnv := filepath.Join(tmp, "client-env")
		capturedPT := filepath.Join(tmp, "pt-val")

		logPath := withFakeCLIScript(t, "container", fmt.Sprintf(`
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
printf 'DYLD_INSERT_LIBRARIES=%%s\nLD_PRELOAD=%%s\nAPI_SECRET=%%s\n' "${DYLD_INSERT_LIBRARIES-}" "${LD_PRELOAD-}" "${API_SECRET-}" > %q
printf '%%s' "${PT_PEM-}" > %q
exit 0`, capturedPayload, capturedHostEnv, capturedPT))

		err := NewApple(Stdio{}).RunInteractive(RunConfig{
			ContainerName: "c",
			ImageName:     "img:1",
			HostPath:      "/p",
			WorkspacePath: "/p",
			Env: map[string]string{
				"API_SECRET":            "apple-secret-value-999",
				"DYLD_INSERT_LIBRARIES": "/nonexistent/evil.dylib",
				"LD_PRELOAD":            "/nonexistent/evil.so",
				"K_EMPTY":               "",
				"K_SPECIAL":             `hello "world" # hash $HOME a=b==c`,
			},
			PassthroughEnv: []string{"PT_PEM", "API_SECRET"}, // API_SECRET overridden by Env
		})
		if err != nil {
			t.Fatalf("RunInteractive error: %v", err)
		}

		calls := fakeCLICalls(t, logPath)
		if len(calls) != 1 {
			t.Fatalf("expected 1 container call, got %q", calls)
		}
		if !strings.Contains(calls[0], "--env-file "+envPipeFDPath) {
			t.Errorf("expected --env-file %s in argv, got: %s", envPipeFDPath, calls[0])
		}
		if !strings.Contains(calls[0], "-e PT_PEM") {
			t.Errorf("expected name-only -e PT_PEM in argv, got: %s", calls[0])
		}
		if strings.Contains(calls[0], "-e API_SECRET") {
			t.Errorf("overridden API_SECRET must not be passed as -e API_SECRET: %s", calls[0])
		}
		for _, secret := range []string{"apple-secret-value-999", "/nonexistent/evil.dylib", "/nonexistent/evil.so", "BEGIN PRIVATE KEY"} {
			if strings.Contains(calls[0], secret) {
				t.Errorf("Apple CLI argv leaked secret value %q: %s", secret, calls[0])
			}
		}

		// Host container client process environment MUST remain unmodified.
		gotClientEnv, err := os.ReadFile(capturedHostEnv)
		if err != nil {
			t.Fatalf("reading captured client env: %v", err)
		}
		if string(gotClientEnv) != "DYLD_INSERT_LIBRARIES=\nLD_PRELOAD=\nAPI_SECRET=\n" {
			t.Errorf("container client env polluted: %q", string(gotClientEnv))
		}

		// Host passthrough multi-line PEM arrived intact in client env.
		gotPT, err := os.ReadFile(capturedPT)
		if err != nil || string(gotPT) != pem {
			t.Errorf("host PT_PEM = (%q, %v), want %q", string(gotPT), err, pem)
		}

		// Payload arrived byte-exact via /dev/fd/3 pipe.
		gotPayload, err := os.ReadFile(capturedPayload)
		if err != nil {
			t.Fatalf("reading captured payload: %v", err)
		}
		wantPayload := strings.Join([]string{
			"API_SECRET=apple-secret-value-999",
			"DYLD_INSERT_LIBRARIES=/nonexistent/evil.dylib",
			"K_EMPTY=",
			`K_SPECIAL=hello "world" # hash $HOME a=b==c`,
			"LD_PRELOAD=/nonexistent/evil.so",
		}, "\n") + "\n"
		if string(gotPayload) != wantPayload {
			t.Errorf("--env-file payload mismatch:\ngot:\n%q\nwant:\n%q", string(gotPayload), wantPayload)
		}
	})

	t.Run("rejects Apple Unicode newlines before invoking container without echoing secret", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			ch   string
		}{
			{"VT", "\v"},
			{"FF", "\f"},
			{"NEL", "\u0085"},
			{"LS", "\u2028"},
			{"PS", "\u2029"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				logPath := withFakeCLIScript(t, "container", "exit 0")
				err := NewApple(Stdio{}).RunInteractive(RunConfig{
					ContainerName: "c",
					ImageName:     "img:1",
					Env:           map[string]string{"JSON_BLOB": "SEKRIT-1" + tc.ch + "SEKRIT-2"},
				})
				if err == nil {
					t.Fatal("expected error for Unicode newline in Apple --env-file")
				}
				if !strings.Contains(err.Error(), "JSON_BLOB") {
					t.Errorf("expected variable name in error, got: %v", err)
				}
				if strings.Contains(err.Error(), "SEKRIT") {
					t.Errorf("error leaked secret value: %v", err)
				}
				if _, statErr := os.Stat(logPath); !os.IsNotExist(statErr) {
					t.Errorf("container CLI should not have been invoked")
				}
			})
		}
	})
}

// TestAppleRuntime_BuildImage_ExecGetsARealFile is the Apple Containers side of the same property
// TestDockerRuntime_BuildImage_ExecGetsARealFile pins: `container build` has to receive the caller's own
// file, not a writer glovebox sits in front of, or exec turns its stdout into a pipe.
func TestAppleRuntime_BuildImage_ExecGetsARealFile(t *testing.T) {
	withFakeCLIScript(t, "container", fdReportingBuildCLI(`builder) exit 0;;`))
	stdout := openTestStream(t, "stdout.log")
	build := openTestStream(t, "build.log")

	t.Run("with no Build, the build writes to Stdout itself", func(t *testing.T) {
		if err := NewApple(Stdio{Stdout: stdout, Stderr: os.Stderr}).BuildImage("/tmp/Dockerfile", "/ctx", "glovebox:base"); err != nil {
			t.Fatalf("BuildImage: %v", err)
		}
		if got := readFileStream(t, stdout); got != stdout.Name() {
			t.Errorf("the container CLI's stdout was %q, want %q", got, stdout.Name())
		}
		if got := readFileStream(t, build); got != "" {
			t.Errorf("Stdio.Build received %q, want nothing", got)
		}
	})

	t.Run("with a Build, the build writes to the file Build resolves to", func(t *testing.T) {
		if err := NewApple(Stdio{Stdout: stdout, Stderr: os.Stderr, Build: func() io.Writer { return build }}).
			BuildImage("/tmp/Dockerfile", "/ctx", "glovebox:base"); err != nil {
			t.Fatalf("BuildImage: %v", err)
		}
		if got := readFileStream(t, build); got != build.Name() {
			t.Errorf("the container CLI's stdout was %q, want %q", got, build.Name())
		}
	})
}
