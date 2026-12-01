package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/joelhelbling/glovebox/internal/ui"
)

func TestStatusSectionsWithNilRuntime(t *testing.T) {
	origRT := rt
	rt = nil
	t.Cleanup(func() { rt = origRT })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}
	gp.IsGlobal = true

	projectDir := filepath.Join(t.TempDir(), "my-app")
	pp := profile.NewProfile()
	pp.Mods = []string{"tools/homebrew-ubuntu"}
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}

	baseSec := buildBaseSection(gp)
	if len(baseSec.Items) == 0 || baseSec.Items[0].Status != ui.StatusWarning || baseSec.Items[0].Note != "Not checked (runtime unavailable)" {
		t.Errorf("unexpected base image status item when rt==nil: %+v", baseSec.Items[0])
	}

	projSec := buildProjectSection(pp, gp)
	if len(projSec.Items) == 0 || projSec.Items[0].Status != ui.StatusWarning || projSec.Items[0].Note != "Not checked (runtime unavailable)" {
		t.Errorf("unexpected project image status item when rt==nil: %+v", projSec.Items[0])
	}

	rtErr := errors.New("no container runtime found\nInstall Docker: https://docs.docker.com/get-docker/")
	contSec := buildContainerSection(projectDir, rtErr)
	var foundRuntime, foundStatus bool
	for _, item := range contSec.Items {
		if item.Label == "Runtime" {
			foundRuntime = true
			if item.Status != ui.StatusWarning || item.Value != "no container runtime found" {
				t.Errorf("unexpected container runtime item when rt==nil: %+v", item)
			}
		}
		if item.Label == "Status" {
			foundStatus = true
			if item.Status != ui.StatusWarning || item.Value != "Unknown" {
				t.Errorf("unexpected container status item when rt==nil: %+v", item)
			}
		}
	}
	if !foundRuntime {
		t.Error("expected Runtime item in container section when rt==nil")
	}
	if !foundStatus {
		t.Error("expected Status item in container section")
	}
}

func TestRunStatusInvalidRuntimeOverrideFailsFast(t *testing.T) {
	origRT := rt
	origOverride := runtimeOverride
	rt = nil
	runtimeOverride = "bogus"
	t.Cleanup(func() {
		rt = origRT
		runtimeOverride = origOverride
	})

	err := runStatus(nil, nil)
	if err == nil {
		t.Fatal("expected error for unknown runtime override")
	}
	if !errors.Is(err, runtime.ErrUnknownRuntime) {
		t.Errorf("expected errors.Is(err, runtime.ErrUnknownRuntime), got: %v", err)
	}
}

func TestEffectiveRuntimeOverrideEnv(t *testing.T) {
	origOverride := runtimeOverride
	t.Cleanup(func() { runtimeOverride = origOverride })

	t.Run("flag takes precedence over GLOVEBOX_RUNTIME", func(t *testing.T) {
		t.Setenv("GLOVEBOX_RUNTIME", "docker")
		runtimeOverride = "apple"
		if got := effectiveRuntimeOverride(); got != "apple" {
			t.Errorf("effectiveRuntimeOverride() = %q, want %q", got, "apple")
		}
	})

	t.Run("falls back to GLOVEBOX_RUNTIME when flag empty", func(t *testing.T) {
		t.Setenv("GLOVEBOX_RUNTIME", "  docker  ")
		runtimeOverride = ""
		if got := effectiveRuntimeOverride(); got != "docker" {
			t.Errorf("effectiveRuntimeOverride() = %q, want %q", got, "docker")
		}
	})
}

func TestRunStatusInvalidEnvRuntimeFailsFast(t *testing.T) {
	origRT := rt
	origOverride := runtimeOverride
	rt = nil
	runtimeOverride = ""
	t.Setenv("GLOVEBOX_RUNTIME", "bogus-env-rt")
	t.Cleanup(func() {
		rt = origRT
		runtimeOverride = origOverride
	})

	err := runStatus(nil, nil)
	if err == nil {
		t.Fatal("expected error for unknown GLOVEBOX_RUNTIME")
	}
	if !errors.Is(err, runtime.ErrUnknownRuntime) {
		t.Errorf("expected errors.Is(err, runtime.ErrUnknownRuntime), got: %v", err)
	}
}

// stubRuntime is a configurable runtime.Runtime for testing cmd/ behavior.
type stubRuntime struct {
	id                string
	name              string
	caps              runtime.Capabilities
	imageDigests      map[string]string
	imageDigestErr    error
	afterBuildDigest  map[string]string
	buildErr          error
	buildCalls        []string
	images            []string
	listImagesErr     error
	containerStates   map[string]*runtime.ContainerState
	inspectQueue      []*runtime.ContainerState // answered in order, for tests that need a container to change state between inspects
	inspectCalls      []string
	inspectErr        error
	containers        []runtime.ContainerInfo
	listContainersErr error
	diffs             map[string][]runtime.FileDiff
	diffErr           error
	diffCalls         []string
	stopped           []string
	stopErr           error
	removed           []string
	runCalls          []runtime.RunConfig
	startCalls        []string
	attachCalls       []string
}

func (s *stubRuntime) ID() string {
	if s.id != "" {
		return s.id
	}
	if s.name == "Apple Containers" {
		return "apple"
	}
	return "docker"
}
func (s *stubRuntime) Name() string { return s.name }
func (s *stubRuntime) ImageExists(name string) bool {
	if s.imageDigests == nil {
		return true
	}
	_, ok := s.imageDigests[name]
	return ok
}
func (s *stubRuntime) GetImageDigest(name string) (string, error) {
	if s.imageDigestErr != nil {
		return "", s.imageDigestErr
	}
	if s.imageDigests == nil {
		return "sha256:abc", nil
	}
	if d, ok := s.imageDigests[name]; ok {
		return d, nil
	}
	return "", runtime.ErrImageNotFound
}
func (s *stubRuntime) BuildImage(_ string, _ string, imageName string) error {
	s.buildCalls = append(s.buildCalls, imageName)
	if s.buildErr != nil {
		return s.buildErr
	}
	if s.afterBuildDigest != nil {
		if d, ok := s.afterBuildDigest[imageName]; ok {
			if s.imageDigests == nil {
				s.imageDigests = make(map[string]string)
			}
			s.imageDigests[imageName] = d
		}
	}
	return nil
}
func (s *stubRuntime) RemoveImage(string) error { return nil }
func (s *stubRuntime) ListImages(string) ([]string, error) {
	if s.listImagesErr != nil {
		return nil, s.listImagesErr
	}
	return s.images, nil
}
func (s *stubRuntime) ContainerExists(name string) bool {
	if s.containerStates == nil {
		return false
	}
	st, ok := s.containerStates[name]
	return ok && st != nil && st.Exists
}
func (s *stubRuntime) ContainerRunning(name string) bool {
	if s.containerStates == nil {
		return false
	}
	st, ok := s.containerStates[name]
	return ok && st != nil && st.Exists && st.Running
}
func (s *stubRuntime) InspectContainer(name string) (*runtime.ContainerState, error) {
	s.inspectCalls = append(s.inspectCalls, name)
	if s.inspectErr != nil {
		return nil, s.inspectErr
	}
	if len(s.inspectQueue) > 0 {
		state := s.inspectQueue[0]
		s.inspectQueue = s.inspectQueue[1:]
		if state != nil {
			return state, nil
		}
	}
	if s.containerStates != nil {
		if st, ok := s.containerStates[name]; ok && st != nil {
			return st, nil
		}
	}
	return &runtime.ContainerState{Exists: false}, nil
}
func (s *stubRuntime) RunInteractive(cfg runtime.RunConfig) error {
	s.runCalls = append(s.runCalls, cfg)
	return nil
}
func (s *stubRuntime) StartInteractive(name string) error {
	s.startCalls = append(s.startCalls, name)
	return nil
}
func (s *stubRuntime) Attach(name, _, _ string) error {
	s.attachCalls = append(s.attachCalls, name)
	return nil
}
func (s *stubRuntime) StopContainer(name string) error {
	s.stopped = append(s.stopped, name)
	if s.stopErr != nil {
		return s.stopErr
	}
	if s.containerStates != nil {
		if st, ok := s.containerStates[name]; ok && st != nil {
			st.Running = false
		}
	}
	return nil
}
func (s *stubRuntime) RemoveContainer(name string) error {
	s.removed = append(s.removed, name)
	if s.containerStates != nil {
		delete(s.containerStates, name)
	}
	return nil
}
func (s *stubRuntime) ForceRemoveContainer(name string) error { return s.RemoveContainer(name) }
func (s *stubRuntime) ListContainers(filterName string, all bool) ([]runtime.ContainerInfo, error) {
	if s.listContainersErr != nil {
		return nil, s.listContainersErr
	}
	var out []runtime.ContainerInfo
	for _, c := range s.containers {
		if !all && c.Status != "running" {
			continue
		}
		if filterName != "" && !strings.Contains(c.Name, filterName) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}
func (s *stubRuntime) Diff(name string) ([]runtime.FileDiff, error) {
	s.diffCalls = append(s.diffCalls, name)
	if s.diffErr != nil {
		return nil, s.diffErr
	}
	if s.diffs != nil {
		return s.diffs[name], nil
	}
	return nil, nil
}
func (s *stubRuntime) Commit(string, string) error        { return nil }
func (s *stubRuntime) Capabilities() runtime.Capabilities { return s.caps }

func TestStatusContainerSectionRuntimeAndPassthroughEnv(t *testing.T) {
	origRT := rt
	rt = &stubRuntime{name: "Apple Containers"}
	t.Cleanup(func() { rt = origRT })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("TEST_SET_VAR", "secret")
	t.Setenv("TEST_UNSET_VAR", "")

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	gp.PassthroughEnv = []string{"TEST_SET_VAR", "TEST_UNSET_VAR"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	projectDir := filepath.Join(t.TempDir(), "my-app")
	sec := buildContainerSection(projectDir, nil)

	var foundRuntime, foundPassthrough, foundSet, foundUnset bool
	for _, item := range sec.Items {
		if item.Label == "Runtime" && item.Value == "Apple Containers" {
			foundRuntime = true
		}
		if item.Label == "Passthrough" && item.Value == "2 configured" {
			foundPassthrough = true
		}
		if item.IsList && item.Value == "TEST_SET_VAR (set on host)" && item.Status == ui.StatusOK {
			foundSet = true
		}
		if item.IsList && item.Value == "TEST_UNSET_VAR (not set on host)" && item.Status == ui.StatusWarning {
			foundUnset = true
		}
	}

	if !foundRuntime {
		t.Errorf("expected Runtime item with Apple Containers, got items: %+v", sec.Items)
	}
	if !foundPassthrough {
		t.Errorf("expected Passthrough header item, got items: %+v", sec.Items)
	}
	if !foundSet {
		t.Errorf("expected TEST_SET_VAR (set) list item, got items: %+v", sec.Items)
	}
	if !foundUnset {
		t.Errorf("expected TEST_UNSET_VAR (not set on host) list item, got items: %+v", sec.Items)
	}
}

func TestStatusCommittedChangesAndStaleContainer(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("KEEP_VAR", "new-secret-value")
	t.Setenv("ADDED_VAR", "added-secret-value")
	t.Setenv("REMOVED_VAR", "")

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	gp.PassthroughEnv = []string{"KEEP_VAR", "ADDED_VAR"}
	gp.SetImageDigest("docker", "sha256:base-built")
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}
	gp.IsGlobal = true

	projectDir := filepath.Join(t.TempDir(), "my-app")
	pp := profile.NewProfile()
	pp.Mods = []string{"tools/homebrew-ubuntu"}
	pp.SetImageDigest("docker", "sha256:proj-built")
	pp.SetBaseDigest("docker", "sha256:base-old")
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}

	cName := docker.ContainerName(projectDir)
	origRT := rt
	rt = &stubRuntime{
		id:   "docker",
		name: "Docker",
		caps: runtime.Capabilities{SupportsDiff: true, SupportsCommit: true},
		imageDigests: map[string]string{
			"glovebox:base": pp.Build.BaseDigests["docker"] + "-changed",
			pp.ImageName():  "sha256:proj-committed",
		},
		containerStates: map[string]*runtime.ContainerState{
			cName: {
				Exists:      true,
				Running:     true,
				ImageDigest: "sha256:proj-old-container",
				Env: map[string]string{
					"KEEP_VAR":    "old-secret-value",
					"REMOVED_VAR": "stale-val",
				},
				Labels: map[string]string{
					runtime.PassthroughEnvLabel: "KEEP_VAR,REMOVED_VAR",
				},
			},
		},
	}
	t.Cleanup(func() { rt = origRT })

	// Project section should flag committed changes & base drift on Docker
	projSec := buildProjectSection(pp, gp)
	if projSec.Items[0].Status != ui.StatusWarning || !strings.Contains(projSec.Items[0].Note, "committed changes") {
		t.Errorf("expected committed-changes warning on project image, got: %+v", projSec.Items[0])
	}
	var foundBaseDrift bool
	for _, item := range projSec.Items {
		if strings.Contains(item.Value, "Base image has changed") && item.Status == ui.StatusWarning {
			foundBaseDrift = true
		}
	}
	if !foundBaseDrift {
		t.Errorf("expected base image drift warning in project section, got: %+v", projSec.Items)
	}

	// Container section (even when running) should flag stale image and bidirectional env drift without leaking values
	contSec := buildContainerSection(projectDir, nil)
	var foundStaleImg, foundEnvDrift bool
	for _, item := range contSec.Items {
		if item.Label == "Image" && item.Status == ui.StatusWarning && strings.Contains(item.Value, "Stale") {
			foundStaleImg = true
		}
		if item.Label == "Env Drift" && item.Status == ui.StatusWarning {
			foundEnvDrift = true
			if !strings.Contains(item.Value, "added: ADDED_VAR") ||
				!strings.Contains(item.Value, "removed: REMOVED_VAR") ||
				!strings.Contains(item.Value, "changed: KEEP_VAR") {
				t.Errorf("unexpected Env Drift summary: %q", item.Value)
			}
			if strings.Contains(item.Value, "secret") || strings.Contains(item.Value, "stale-val") {
				t.Errorf("Env Drift leaked secret values: %q", item.Value)
			}
		}
	}
	if !foundStaleImg {
		t.Errorf("expected stale image item in container section, got: %+v", contSec.Items)
	}
	if !foundEnvDrift {
		t.Errorf("expected Env Drift item in container section, got: %+v", contSec.Items)
	}

	// Cross-runtime check: switching to Apple Containers (no recorded apple digest, SupportsCommit=false) -> no false warnings
	rt = &stubRuntime{
		id:   "apple",
		name: "Apple Containers",
		caps: runtime.Capabilities{SupportsDiff: false, SupportsCommit: false},
		imageDigests: map[string]string{
			"glovebox:base": "sha256:apple-base",
			pp.ImageName():  "sha256:apple-proj",
		},
	}
	appleProjSec := buildProjectSection(pp, gp)
	if appleProjSec.Items[0].Status != ui.StatusOK || appleProjSec.Items[0].Note != "" {
		t.Errorf("expected no false committed-changes warning on apple runtime, got: %+v", appleProjSec.Items[0])
	}
	for _, item := range appleProjSec.Items {
		if strings.Contains(item.Value, "Base image has changed") {
			t.Errorf("expected no false base drift warning on apple runtime, got: %+v", item)
		}
	}
}

func TestStatusDockerfileDriftStates(t *testing.T) {
	allStates := []string{
		"Up to date",
		"Dockerfile regenerated; image not rebuilt",
		"Profile has changed since last build",
		"Modified since generation",
	}

	assertExactDockerfileState := func(t *testing.T, items []ui.StatusItem, wantState string, wantStatus ui.ItemStatus) {
		t.Helper()
		var matched []ui.StatusItem
		for _, item := range items {
			for _, s := range allStates {
				if item.Value == s {
					matched = append(matched, item)
				}
			}
		}
		if len(matched) != 1 {
			t.Fatalf("expected exactly 1 Dockerfile state item (%q), got %d: %+v (all items: %+v)", wantState, len(matched), matched, items)
		}
		if matched[0].Value != wantState || matched[0].Status != wantStatus {
			t.Errorf("got Dockerfile state %+v, want Value=%q Status=%v", matched[0], wantState, wantStatus)
		}
	}

	setupBase := func(t *testing.T) (*profile.Profile, string) {
		t.Helper()
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)

		globalPath, err := profile.GlobalPath()
		if err != nil {
			t.Fatal(err)
		}
		gp := profile.NewProfile()
		gp.Mods = []string{"os/ubuntu"}
		df, err := generator.GenerateBase(gp.Mods)
		if err != nil {
			t.Fatal(err)
		}
		d := digest.Calculate(df)
		gp.UpdateBuildInfo(d)
		gp.SetBuiltDockerfileDigest("docker", d)
		gp.SetImageDigest("docker", "sha256:base-v1")
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}
		gp.IsGlobal = true
		if err := os.WriteFile(gp.DockerfilePath(), []byte(df), 0644); err != nil {
			t.Fatal(err)
		}
		return gp, df
	}

	origRT := rt
	t.Cleanup(func() { rt = origRT })

	dockerRT := &stubRuntime{
		id:           "docker",
		name:         "Docker",
		imageDigests: map[string]string{"glovebox:base": "sha256:base-v1"},
	}

	t.Run("up to date", func(t *testing.T) {
		rt = dockerRT
		gp, _ := setupBase(t)
		sec := buildBaseSection(gp)
		assertExactDockerfileState(t, sec.Items, "Up to date", ui.StatusOK)
	})

	t.Run("profile changed never prints Up to date alongside drift", func(t *testing.T) {
		rt = dockerRT
		gp, _ := setupBase(t)
		gp.AddMod("editors/vim-ubuntu")
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}
		sec := buildBaseSection(gp)
		assertExactDockerfileState(t, sec.Items, "Profile has changed since last build", ui.StatusWarning)
	})

	t.Run("Dockerfile regenerated but image not rebuilt", func(t *testing.T) {
		rt = dockerRT
		gp, _ := setupBase(t)
		gp.AddMod("editors/vim-ubuntu")
		newDF, err := generator.GenerateBase(gp.Mods)
		if err != nil {
			t.Fatal(err)
		}
		// Simulate --generate-only: writes Dockerfile and updates DockerfileDigest, leaves BuiltDockerfileDigests untouched
		if err := os.WriteFile(gp.DockerfilePath(), []byte(newDF), 0644); err != nil {
			t.Fatal(err)
		}
		gp.UpdateBuildInfo(digest.Calculate(newDF))
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}

		sec := buildBaseSection(gp)
		assertExactDockerfileState(t, sec.Items, "Dockerfile regenerated; image not rebuilt", ui.StatusWarning)
	})

	t.Run("Dockerfile edited by hand", func(t *testing.T) {
		rt = dockerRT
		gp, df := setupBase(t)
		if err := os.WriteFile(gp.DockerfilePath(), []byte(df+"\n# manual edit\n"), 0644); err != nil {
			t.Fatal(err)
		}
		sec := buildBaseSection(gp)
		assertExactDockerfileState(t, sec.Items, "Modified since generation", ui.StatusWarning)
	})

	t.Run("legacy profile without BuiltDockerfileDigests prints Up to date", func(t *testing.T) {
		rt = dockerRT
		gp, _ := setupBase(t)
		gp.Build.BuiltDockerfileDigests = nil
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}
		sec := buildBaseSection(gp)
		assertExactDockerfileState(t, sec.Items, "Up to date", ui.StatusOK)
	})

	t.Run("cross-runtime: regenerated Dockerfile warns on docker but not on apple without built digest", func(t *testing.T) {
		gp, _ := setupBase(t)
		gp.AddMod("editors/vim-ubuntu")
		newDF, err := generator.GenerateBase(gp.Mods)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(gp.DockerfilePath(), []byte(newDF), 0644); err != nil {
			t.Fatal(err)
		}
		gp.UpdateBuildInfo(digest.Calculate(newDF))
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}

		rt = dockerRT
		dockerSec := buildBaseSection(gp)
		assertExactDockerfileState(t, dockerSec.Items, "Dockerfile regenerated; image not rebuilt", ui.StatusWarning)

		rt = &stubRuntime{
			id:           "apple",
			name:         "Apple Containers",
			imageDigests: map[string]string{"glovebox:base": "sha256:apple-base"},
		}
		appleSec := buildBaseSection(gp)
		assertExactDockerfileState(t, appleSec.Items, "Up to date", ui.StatusOK)
	})

	t.Run("project section shows regenerated state and rebuild hint", func(t *testing.T) {
		gp, _ := setupBase(t)
		projectDir := filepath.Join(t.TempDir(), "proj-status")
		pp := profile.NewProfile()
		pp.Mods = []string{"editors/vim-ubuntu"}
		projDF1, err := generator.GenerateProject(pp.Mods, gp.Mods)
		if err != nil {
			t.Fatal(err)
		}
		pp.UpdateBuildInfo(digest.Calculate(projDF1))
		pp.SetBuiltDockerfileDigest("docker", digest.Calculate(projDF1))
		pp.SetBaseDigest("docker", "sha256:base-v1")
		if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
			t.Fatal(err)
		}

		pp.AddMod("ai/claude-code")
		projDF2, err := generator.GenerateProject(pp.Mods, gp.Mods)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pp.DockerfilePath(), []byte(projDF2), 0644); err != nil {
			t.Fatal(err)
		}
		pp.UpdateBuildInfo(digest.Calculate(projDF2))
		if err := pp.Save(); err != nil {
			t.Fatal(err)
		}

		rt = &stubRuntime{
			id:   "docker",
			name: "Docker",
			imageDigests: map[string]string{
				"glovebox:base": "sha256:base-v1",
				pp.ImageName():  "sha256:proj-v1",
			},
		}
		projSec := buildProjectSection(pp, gp)
		assertExactDockerfileState(t, projSec.Items, "Dockerfile regenerated; image not rebuilt", ui.StatusWarning)
		var foundNote bool
		for _, item := range projSec.Items {
			if item.Value == "Dockerfile regenerated; image not rebuilt" && item.Note == "Run 'glovebox build' to rebuild." {
				foundNote = true
			}
		}
		if !foundNote {
			t.Errorf("expected project rebuild hint note, got items: %+v", projSec.Items)
		}
	})
}

func TestStatusContainerChangesFilteringAndAgreement(t *testing.T) {
	origRT := rt
	origReader := promptReader
	t.Cleanup(func() {
		rt = origRT
		promptReader = origReader
	})

	toRawLines := func(diffs []runtime.FileDiff) []string {
		lines := make([]string, 0, len(diffs))
		for _, d := range diffs {
			lines = append(lines, fmt.Sprintf("%s %s", d.ChangeType, d.Path))
		}
		return lines
	}

	cases := []struct {
		name       string
		diffs      []runtime.FileDiff
		wantChange bool
	}{
		{
			name: "noise-only shell startup diff agrees across status, run, and --fresh",
			diffs: []runtime.FileDiff{
				{ChangeType: "A", Path: "/my-app"},
				{ChangeType: "C", Path: "/home"},
				{ChangeType: "C", Path: "/home/dev"},
				{ChangeType: "A", Path: "/home/dev/.bash_history"},
				{ChangeType: "A", Path: "/home/dev/.zcompdump"},
				{ChangeType: "A", Path: "/home/dev/.cache"},
				{ChangeType: "A", Path: "/home/dev/.cache/fish"},
				{ChangeType: "A", Path: "/home/dev/.cache/fish/generated_completions"},
				{ChangeType: "C", Path: "/home/dev/.local"},
				{ChangeType: "A", Path: "/home/dev/.local/share"},
				{ChangeType: "A", Path: "/home/dev/.local/share/fish"},
				{ChangeType: "A", Path: "/home/dev/.local/share/fish/fish_history"},
			},
			wantChange: false,
		},
		{
			name: "realistic /etc edit reports filtered diff count and agrees with run and --fresh",
			diffs: []runtime.FileDiff{
				{ChangeType: "A", Path: "/my-app"},
				{ChangeType: "C", Path: "/home"},
				{ChangeType: "C", Path: "/home/dev"},
				{ChangeType: "A", Path: "/home/dev/.bash_history"},
				{ChangeType: "C", Path: "/etc"},
				{ChangeType: "A", Path: "/etc/custom.conf"},
			},
			wantChange: true,
		},
		{
			name: "realistic apt install (9 meaningful lines > 3 summary display cap) reports filtered count not display line count",
			diffs: []runtime.FileDiff{
				{ChangeType: "A", Path: "/my-app"},
				{ChangeType: "C", Path: "/var"},
				{ChangeType: "C", Path: "/var/lib"},
				{ChangeType: "C", Path: "/var/lib/dpkg"},
				{ChangeType: "C", Path: "/var/lib/dpkg/status"},
				{ChangeType: "C", Path: "/usr"},
				{ChangeType: "C", Path: "/usr/bin"},
				{ChangeType: "A", Path: "/usr/bin/jq"},
				{ChangeType: "C", Path: "/usr/lib"},
				{ChangeType: "A", Path: "/usr/lib/libjq.so.1"},
				{ChangeType: "A", Path: "/usr/lib/libonig.so.5"},
				{ChangeType: "C", Path: "/usr/share"},
				{ChangeType: "A", Path: "/usr/share/doc/jq"},
				{ChangeType: "A", Path: "/usr/share/man/man1/jq.1.gz"},
			},
			wantChange: true,
		},
		{
			name: "deleted dotfile agrees across status, run, and --fresh",
			diffs: []runtime.FileDiff{
				{ChangeType: "A", Path: "/my-app"},
				{ChangeType: "C", Path: "/home"},
				{ChangeType: "C", Path: "/home/dev"},
				{ChangeType: "A", Path: "/home/dev/.bash_history"},
				{ChangeType: "D", Path: "/home/dev/.bashrc"},
			},
			wantChange: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpHome := t.TempDir()
			t.Setenv("HOME", tmpHome)
			projectDir := filepath.Join(t.TempDir(), "my-app")
			if err := os.MkdirAll(projectDir, 0755); err != nil {
				t.Fatal(err)
			}
			cName := docker.ContainerName(projectDir)
			wsPath := "/my-app"

			rt = &stubRuntime{
				id:   "docker",
				name: "Docker",
				caps: runtime.Capabilities{SupportsDiff: true, SupportsCommit: true},
				imageDigests: map[string]string{
					"glovebox:base": "sha256:base",
				},
				containerStates: map[string]*runtime.ContainerState{
					cName: {Exists: true, Running: false, ImageDigest: "sha256:base"},
				},
				diffs: map[string][]runtime.FileDiff{
					cName: tc.diffs,
				},
			}

			rawLines := toRawLines(tc.diffs)
			summary := summarizeChanges(rawLines, wsPath)
			filtered := filterNoise(rawLines, wsPath)

			hasSummary := len(summary) > 0
			if hasSummary != tc.wantChange {
				t.Fatalf("summarizeChanges hasChanges=%v, want %v (summary=%v)", hasSummary, tc.wantChange, summary)
			}

			// Check status agrees with summarizeChanges and uses len(filtered) for the count
			sec := buildContainerSection(projectDir, nil)
			var changesItem *ui.StatusItem
			for i := range sec.Items {
				if sec.Items[i].Label == "Changes" {
					changesItem = &sec.Items[i]
					break
				}
			}

			if !hasSummary {
				if changesItem != nil {
					t.Errorf("status reported Changes %+v when summarizeChanges was empty", *changesItem)
				}
			} else {
				if changesItem == nil {
					t.Fatalf("status omitted Changes item when summarizeChanges=%v", summary)
				}
				wantVal := fmt.Sprintf("%d uncommitted", len(filtered))
				if changesItem.Value != wantVal || changesItem.Status != ui.StatusWarning {
					t.Errorf("status Changes = %+v, want Value=%q Status=StatusWarning (summary had %d display lines)",
						*changesItem, wantVal, len(summary))
				}
			}

			// Check run --fresh confirmation agrees with status and summarizeChanges
			promptReader = strings.NewReader("") // EOF aborts if prompted
			freshErr := confirmFreshDiscard(cName, wsPath)
			if !hasSummary {
				if freshErr != nil {
					t.Errorf("confirmFreshDiscard prompted/errored on clean container: %v", freshErr)
				}
			} else {
				if !errors.Is(freshErr, ErrAborted) {
					t.Errorf("confirmFreshDiscard = %v, want ErrAborted (prompt expected when status shows changes)", freshErr)
				}
			}
		})
	}
}

func TestStatusSecretsDisplayAndSafetyWarnings(t *testing.T) {
	origRT := rt
	rt = &stubRuntime{id: "docker", name: "Docker"}
	t.Cleanup(func() { rt = origRT })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalSecret := "SUPER_SECRET_GLOBAL_KEY_111"
	projectSecret := "SUPER_SECRET_PROJECT_KEY_222"
	overrideSecret := "SUPER_SECRET_OVERRIDE_KEY_333"

	globalEnvPath := filepath.Join(tmpHome, ".glovebox", "env")
	if err := os.MkdirAll(filepath.Dir(globalEnvPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalEnvPath, []byte(
		"GLOBAL_ONLY="+globalSecret+"\nSHARED_KEY="+globalSecret+"\n",
	), 0644); err != nil { // intentionally loose perms to trigger warning
		t.Fatal(err)
	}

	projectDir := filepath.Join(t.TempDir(), "my-repo")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", projectDir).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

	projEnvPath := filepath.Join(projectDir, ".glovebox", "env")
	if err := os.MkdirAll(filepath.Dir(projEnvPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projEnvPath, []byte(
		"PROJECT_ONLY="+projectSecret+"\nSHARED_KEY="+overrideSecret+"\n",
	), 0600); err != nil {
		t.Fatal(err)
	}

	sec := buildContainerSection(projectDir, nil)
	rendered := ui.NewStatus().Render([]ui.StatusSection{sec})

	// Never leak any secret value in status output
	for _, secret := range []string{globalSecret, projectSecret, overrideSecret} {
		if strings.Contains(rendered, secret) {
			t.Errorf("status output leaked secret %q:\n%s", secret, rendered)
		}
	}

	var foundHeader, foundGlobal, foundProject, foundShared, foundPermWarn, foundGitWarn bool
	for _, item := range sec.Items {
		if item.Label == "Secrets" && item.Value == "3 configured" {
			foundHeader = true
		}
		if item.IsList && item.Value == "GLOBAL_ONLY (global file)" {
			foundGlobal = true
		}
		if item.IsList && item.Value == "PROJECT_ONLY (project file)" {
			foundProject = true
		}
		if item.IsList && item.Value == "SHARED_KEY (project file)" {
			foundShared = true
		}
		if item.Status == ui.StatusWarning && strings.Contains(item.Value, "chmod 600") {
			foundPermWarn = true
		}
		if item.Status == ui.StatusWarning && strings.Contains(item.Value, "not ignored by git") {
			foundGitWarn = true
		}
	}
	if !foundHeader || !foundGlobal || !foundProject || !foundShared {
		t.Errorf("expected Secrets header and 3 source-attributed items, got:\n%s\nitems=%+v", rendered, sec.Items)
	}
	if !foundPermWarn {
		t.Errorf("expected permission warning suggesting chmod 600, got items: %+v", sec.Items)
	}
	if !foundGitWarn {
		t.Errorf("expected git not-ignored warning, got items: %+v", sec.Items)
	}
}

// TestStatusPassthroughEnvOverriddenByEnvFiles covers the review finding that a name in
// passthrough_env was shown as "(set on host)" even when an env file provided the winning
// value: such names are now shown as "<NAME> (overridden by project file)" /
// "(overridden by global file)", while names whose winning source really is the host keep
// the existing "(set on host)" / "(not set on host)" rendering.
//
// Note on the '(overridden by -e flag)' variant: the status rendering reuses the envfile
// Source strings, so a name whose winning source is envfile.SourceCLI would render exactly
// that wording. `glovebox status` has no -e flag (only `glovebox run` defines -e and passes
// CLIOverrides to envfile.Resolve), so that variant is not reachable from buildContainerSection
// and is not asserted here.
func TestStatusPassthroughEnvOverriddenByEnvFiles(t *testing.T) {
	origRT := rt
	rt = &stubRuntime{id: "docker", name: "Docker"}
	t.Cleanup(func() { rt = origRT })

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	hostSecret := "HOST_PASSTHROUGH_SECRET_111"
	globalSecret := "GLOBAL_FILE_SECRET_222"
	projectSecret := "PROJECT_FILE_SECRET_333"

	t.Setenv("PT_GLOBAL_FILE", hostSecret)
	t.Setenv("PT_PROJECT_FILE", hostSecret)
	t.Setenv("PT_HOST_ONLY", hostSecret)
	t.Setenv("PT_NOT_SET_ON_HOST", "")

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	gp.PassthroughEnv = []string{"PT_GLOBAL_FILE", "PT_PROJECT_FILE", "PT_HOST_ONLY", "PT_NOT_SET_ON_HOST"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}

	globalEnvPath := filepath.Join(tmpHome, ".glovebox", "env")
	if err := os.MkdirAll(filepath.Dir(globalEnvPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalEnvPath, []byte(
		"PT_GLOBAL_FILE="+globalSecret+"\nPT_PROJECT_FILE="+globalSecret+"\n",
	), 0600); err != nil {
		t.Fatal(err)
	}

	projectDir := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	projEnvPath := filepath.Join(projectDir, ".glovebox", "env")
	if err := os.MkdirAll(filepath.Dir(projEnvPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projEnvPath, []byte("PT_PROJECT_FILE="+projectSecret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	sec := buildContainerSection(projectDir, nil)
	rendered := ui.NewStatus().Render([]ui.StatusSection{sec})

	// (d) No secret value may appear anywhere in the rendered status output.
	for _, secret := range []string{hostSecret, globalSecret, projectSecret} {
		if strings.Contains(rendered, secret) {
			t.Errorf("status output leaked secret %q:\n%s", secret, rendered)
		}
	}

	wants := []struct {
		name   string
		value  string
		status ui.ItemStatus
	}{
		{"PT_PROJECT_FILE", "PT_PROJECT_FILE (overridden by project file)", ui.StatusOK},
		{"PT_GLOBAL_FILE", "PT_GLOBAL_FILE (overridden by global file)", ui.StatusOK},
		{"PT_HOST_ONLY", "PT_HOST_ONLY (set on host)", ui.StatusOK},
		{"PT_NOT_SET_ON_HOST", "PT_NOT_SET_ON_HOST (not set on host)", ui.StatusWarning},
	}

	// Only look at the list items under the "Passthrough" header; the same names also
	// appear once under "Secrets", which is expected and correct.
	var passthroughItems []ui.StatusItem
	inPassthrough := false
	for _, item := range sec.Items {
		if item.Label == "Passthrough" {
			if item.Value == "4 configured" {
				inPassthrough = true
			}
			continue
		}
		if inPassthrough && item.IsList {
			passthroughItems = append(passthroughItems, item)
		}
	}
	if !inPassthrough {
		t.Fatalf("expected Passthrough header with 4 configured, got items: %+v", sec.Items)
	}

	for _, w := range wants {
		var matched []ui.StatusItem
		for _, item := range passthroughItems {
			if item.Value == w.name || strings.HasPrefix(item.Value, w.name+" (") {
				matched = append(matched, item)
			}
		}
		if len(matched) != 1 {
			t.Errorf("expected exactly 1 passthrough item for %s, got %d: %+v (all items: %+v)", w.name, len(matched), matched, sec.Items)
			continue
		}
		if matched[0].Value != w.value || matched[0].Status != w.status {
			t.Errorf("passthrough item for %s = %+v, want Value=%q Status=%v", w.name, matched[0], w.value, w.status)
		}
	}

	// File-overridden names must never claim the host value is used.
	for _, name := range []string{"PT_GLOBAL_FILE", "PT_PROJECT_FILE"} {
		for _, item := range passthroughItems {
			if strings.HasPrefix(item.Value, name+" (set on host") || strings.HasPrefix(item.Value, name+" (not set on host") {
				t.Errorf("passthrough item for overridden %s claims host usage: %+v", name, item)
			}
		}
	}
}
