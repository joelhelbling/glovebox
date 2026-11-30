package runtime

import (
	"errors"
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

	t.Run("env vars sorted deterministically", func(t *testing.T) {
		args := rt.buildRunArgs(RunConfig{
			ContainerName: "test",
			ImageName:     "test:latest",
			HostPath:      "/path",
			WorkspacePath: "/workspace",
			Env:           map[string]string{"ZZZ": "last", "AAA": "first"},
		})

		argsStr := strings.Join(args, " ")
		if !strings.Contains(argsStr, "-e AAA=first") {
			t.Error("expected AAA env var in args")
		}
		if !strings.Contains(argsStr, "-e ZZZ=last") {
			t.Error("expected ZZZ env var in args")
		}

		// Verify AAA comes before ZZZ
		aIdx := strings.Index(argsStr, "AAA")
		zIdx := strings.Index(argsStr, "ZZZ")
		if aIdx > zIdx {
			t.Error("env vars should be sorted: AAA before ZZZ")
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
