package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
)

func TestCollectProfileDriftWarnings(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath() error: %v", err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	baseDF, err := generator.GenerateBase(gp.Mods)
	if err != nil {
		t.Fatalf("GenerateBase() error: %v", err)
	}
	gp.UpdateBuildInfo(digest.Calculate(baseDF))
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatalf("SaveTo(global) error: %v", err)
	}
	gp.IsGlobal = true
	if err := os.WriteFile(gp.DockerfilePath(), []byte(baseDF), 0644); err != nil {
		t.Fatalf("WriteFile(base Dockerfile) error: %v", err)
	}

	projectDir := filepath.Join(t.TempDir(), "my-app")
	pp := profile.NewProfile()
	pp.Mods = []string{"editors/vim-ubuntu"}
	projDF, err := generator.GenerateProject(pp.Mods, gp.Mods)
	if err != nil {
		t.Fatalf("GenerateProject() error: %v", err)
	}
	pp.UpdateBuildInfo(digest.Calculate(projDF))
	pp.SetBaseDigest("docker", "sha256:base-v1")
	if err := pp.SaveTo(profile.ProjectPath(projectDir)); err != nil {
		t.Fatalf("SaveTo(project) error: %v", err)
	}
	if err := os.WriteFile(pp.DockerfilePath(), []byte(projDF), 0644); err != nil {
		t.Fatalf("WriteFile(project Dockerfile) error: %v", err)
	}

	stub := &stubRuntime{
		id:   "docker",
		name: "Docker",
		imageDigests: map[string]string{
			"glovebox:base": "sha256:base-v1",
		},
	}

	t.Run("no drift", func(t *testing.T) {
		if got := collectProfileDriftWarnings(projectDir, stub); len(got) != 0 {
			t.Errorf("expected no warnings, got: %v", got)
		}
	})

	t.Run("base image digest changed", func(t *testing.T) {
		stub.imageDigests["glovebox:base"] = "sha256:base-v2"
		defer func() { stub.imageDigests["glovebox:base"] = "sha256:base-v1" }()

		got := collectProfileDriftWarnings(projectDir, stub)
		if len(got) != 1 || !strings.Contains(got[0], "Base image glovebox:base has changed") {
			t.Errorf("unexpected warnings: %v", got)
		}
	})

	t.Run("cross-runtime missing base digest produces no false warning", func(t *testing.T) {
		appleStub := &stubRuntime{
			id:   "apple",
			name: "Apple Containers",
			imageDigests: map[string]string{
				"glovebox:base": "sha256:apple-base-different",
			},
		}
		if got := collectProfileDriftWarnings(projectDir, appleStub); len(got) != 0 {
			t.Errorf("expected no false warnings on apple runtime, got: %v", got)
		}
	})

	t.Run("project Dockerfile manually modified", func(t *testing.T) {
		if err := os.WriteFile(pp.DockerfilePath(), []byte(projDF+"\n# manual edit\n"), 0644); err != nil {
			t.Fatal(err)
		}
		defer os.WriteFile(pp.DockerfilePath(), []byte(projDF), 0644)

		got := collectProfileDriftWarnings(projectDir, stub)
		if len(got) != 1 || !strings.Contains(got[0], "Project Dockerfile has been modified") {
			t.Errorf("expected distinct project Dockerfile modified warning, got: %v", got)
		}
	})

	t.Run("both base and project profiles changed emit distinct messages", func(t *testing.T) {
		gp.AddMod("shells/zsh-ubuntu")
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}
		pp.AddMod("ai/claude-code")
		if err := pp.Save(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			gp.RemoveMod("shells/zsh-ubuntu")
			_ = gp.Save()
			pp.RemoveMod("ai/claude-code")
			_ = pp.Save()
		}()

		got := collectProfileDriftWarnings(projectDir, stub)
		if len(got) != 2 {
			t.Fatalf("expected 2 warnings, got %d: %v", len(got), got)
		}
		if !strings.Contains(got[0], "Base profile has changed since the base image was last built") {
			t.Errorf("expected distinct base profile warning, got: %q", got[0])
		}
		if !strings.Contains(got[1], "Project profile has changed since the project image was last built") {
			t.Errorf("expected distinct project profile warning, got: %q", got[1])
		}
	})

	t.Run("non-fatal generator error does not panic or block", func(t *testing.T) {
		pp.AddMod("nonexistent/bogus-mod")
		if err := pp.Save(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			pp.RemoveMod("nonexistent/bogus-mod")
			_ = pp.Save()
		}()

		// Should silently skip the failing generator check without panicking
		_ = collectProfileDriftWarnings(projectDir, stub)
	})
}

func TestCheckDockerfileDriftStates(t *testing.T) {
	dockerRT := &stubRuntime{id: "docker", name: "Docker"}
	appleRT := &stubRuntime{id: "apple", name: "Apple Containers"}

	setup := func(t *testing.T) (*profile.Profile, string) {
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
		if err := gp.SaveTo(globalPath); err != nil {
			t.Fatal(err)
		}
		gp.IsGlobal = true
		if err := os.WriteFile(gp.DockerfilePath(), []byte(df), 0644); err != nil {
			t.Fatal(err)
		}
		return gp, df
	}

	t.Run("up to date", func(t *testing.T) {
		gp, df := setup(t)
		if got := checkDockerfileDrift(gp, df, dockerRT); got != dockerfileUpToDate {
			t.Errorf("got state %v, want dockerfileUpToDate", got)
		}
	})

	t.Run("profile changed", func(t *testing.T) {
		gp, df := setup(t)
		if got := checkDockerfileDrift(gp, df+"\n# new mod\n", dockerRT); got != dockerfileProfileChanged {
			t.Errorf("got state %v, want dockerfileProfileChanged", got)
		}
	})

	t.Run("Dockerfile edited by hand", func(t *testing.T) {
		gp, df := setup(t)
		if err := os.WriteFile(gp.DockerfilePath(), []byte(df+"\n# manual edit\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if got := checkDockerfileDrift(gp, df, dockerRT); got != dockerfileModified {
			t.Errorf("got state %v, want dockerfileModified", got)
		}
	})

	t.Run("Dockerfile regenerated but image not rebuilt", func(t *testing.T) {
		gp, df := setup(t)
		newDF := df + "\n# regenerated for new mod\n"
		if err := os.WriteFile(gp.DockerfilePath(), []byte(newDF), 0644); err != nil {
			t.Fatal(err)
		}
		// Simulate --generate-only: updates DockerfileDigest without updating BuiltDockerfileDigests
		gp.UpdateBuildInfo(digest.Calculate(newDF))

		if got := checkDockerfileDrift(gp, newDF, dockerRT); got != dockerfileImageBehind {
			t.Errorf("got state %v, want dockerfileImageBehind", got)
		}
	})

	t.Run("cross-runtime missing built digest treated as unknown (no warning)", func(t *testing.T) {
		gp, df := setup(t)
		newDF := df + "\n# regenerated for new mod\n"
		if err := os.WriteFile(gp.DockerfilePath(), []byte(newDF), 0644); err != nil {
			t.Fatal(err)
		}
		gp.UpdateBuildInfo(digest.Calculate(newDF))

		// docker built the old Dockerfile -> warns
		if got := checkDockerfileDrift(gp, newDF, dockerRT); got != dockerfileImageBehind {
			t.Errorf("docker: got state %v, want dockerfileImageBehind", got)
		}
		// apple has no BuiltDockerfileDigests entry -> unknown (no warning)
		if got := checkDockerfileDrift(gp, newDF, appleRT); got != dockerfileUpToDate {
			t.Errorf("apple: got state %v, want dockerfileUpToDate", got)
		}
		// nil runtime -> unknown (no warning)
		if got := checkDockerfileDrift(gp, newDF, nil); got != dockerfileUpToDate {
			t.Errorf("nil runtime: got state %v, want dockerfileUpToDate", got)
		}

		// After apple builds newDF, apple is up to date while docker remains behind
		gp.SetBuiltDockerfileDigest("apple", digest.Calculate(newDF))
		if got := checkDockerfileDrift(gp, newDF, appleRT); got != dockerfileUpToDate {
			t.Errorf("apple after build: got state %v, want dockerfileUpToDate", got)
		}
		if got := checkDockerfileDrift(gp, newDF, dockerRT); got != dockerfileImageBehind {
			t.Errorf("docker while apple built: got state %v, want dockerfileImageBehind", got)
		}
	})

	t.Run("legacy profile without BuiltDockerfileDigests produces no false warnings", func(t *testing.T) {
		gp, df := setup(t)
		gp.Build.BuiltDockerfileDigests = nil
		if got := checkDockerfileDrift(gp, df, dockerRT); got != dockerfileUpToDate {
			t.Errorf("legacy profile up to date: got %v, want dockerfileUpToDate", got)
		}
		if got := checkDockerfileDrift(gp, df+"\n# added mod\n", dockerRT); got != dockerfileProfileChanged {
			t.Errorf("legacy profile changed: got %v, want dockerfileProfileChanged", got)
		}
	})
}

func TestCollectProfileDriftWarningsAfterGenerateOnly(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	globalPath, err := profile.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	baseDF1, err := generator.GenerateBase(gp.Mods)
	if err != nil {
		t.Fatal(err)
	}
	gp.UpdateBuildInfo(digest.Calculate(baseDF1))
	gp.SetBuiltDockerfileDigest("docker", digest.Calculate(baseDF1))
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatal(err)
	}
	gp.IsGlobal = true
	if err := os.WriteFile(gp.DockerfilePath(), []byte(baseDF1), 0644); err != nil {
		t.Fatal(err)
	}

	projectDir := filepath.Join(t.TempDir(), "proj")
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
	if err := os.WriteFile(pp.DockerfilePath(), []byte(projDF1), 0644); err != nil {
		t.Fatal(err)
	}

	dockerStub := &stubRuntime{
		id:           "docker",
		name:         "Docker",
		imageDigests: map[string]string{"glovebox:base": "sha256:base-v1"},
	}
	appleStub := &stubRuntime{
		id:           "apple",
		name:         "Apple Containers",
		imageDigests: map[string]string{"glovebox:base": "sha256:apple-base"},
	}

	// Simulate project add + --generate-only
	pp.AddMod("ai/claude-code")
	projDF2, err := generator.GenerateProject(pp.Mods, gp.Mods)
	if err != nil {
		t.Fatal(err)
	}
	pp.UpdateBuildInfo(digest.Calculate(projDF2))
	if err := pp.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pp.DockerfilePath(), []byte(projDF2), 0644); err != nil {
		t.Fatal(err)
	}

	gotDocker := collectProfileDriftWarnings(projectDir, dockerStub)
	if len(gotDocker) != 1 || !strings.Contains(gotDocker[0], "Project Dockerfile has been regenerated since the project image was last built") {
		t.Errorf("docker warnings = %v, want project regenerated warning", gotDocker)
	}

	// Cross-runtime: apple has no BuiltDockerfileDigests entry -> no false warnings
	if gotApple := collectProfileDriftWarnings(projectDir, appleStub); len(gotApple) != 0 {
		t.Errorf("apple warnings = %v, want none", gotApple)
	}
}

func TestCheckContainerDriftBidirectionalAndLegacy(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	globalPath, _ := profile.GlobalPath()
	gp := profile.NewProfile()
	gp.Mods = []string{"os/ubuntu"}
	gp.PassthroughEnv = []string{"KEEP_KEY", "NEW_KEY", "UNSET_KEY"}
	if err := gp.SaveTo(globalPath); err != nil {
		t.Fatal(err)
	}

	projectDir := filepath.Join(t.TempDir(), "app")

	t.Run("stamped label detects added, removed, and changed without leaking values", func(t *testing.T) {
		t.Setenv("KEEP_KEY", "rotated-secret-123")
		t.Setenv("NEW_KEY", "brand-new-secret-456")
		t.Setenv("UNSET_KEY", "")

		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:old",
			Env: map[string]string{
				"KEEP_KEY": "old-secret",
				"OLD_KEY":  "removed-secret",
				"EDITOR":   "nvim",
			},
			Labels: map[string]string{
				runtime.PassthroughEnvLabel: "KEEP_KEY,OLD_KEY",
			},
		}

		d := checkContainerDrift(projectDir, st, "sha256:new")
		if !d.ImageStale {
			t.Error("expected ImageStale=true")
		}
		summary := d.FormatEnvSummary()
		if !strings.Contains(summary, "added: NEW_KEY") ||
			!strings.Contains(summary, "removed: OLD_KEY") ||
			!strings.Contains(summary, "changed: KEEP_KEY") {
			t.Errorf("unexpected summary: %q", summary)
		}
		for _, secret := range []string{"rotated-secret-123", "brand-new-secret-456", "old-secret", "removed-secret"} {
			if strings.Contains(summary, secret) {
				t.Errorf("summary leaked secret %q: %q", secret, summary)
			}
		}
	})

	t.Run("empty stamped label detects newly added host var", func(t *testing.T) {
		t.Setenv("KEEP_KEY", "val")
		t.Setenv("NEW_KEY", "")
		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:same",
			Env:         map[string]string{"EDITOR": "nvim"},
			Labels:      map[string]string{runtime.PassthroughEnvLabel: ""},
		}
		d := checkContainerDrift(projectDir, st, "sha256:same")
		if d.ImageStale {
			t.Error("expected ImageStale=false")
		}
		if d.FormatEnvSummary() != "added: KEEP_KEY" {
			t.Errorf("got %q, want %q", d.FormatEnvSummary(), "added: KEEP_KEY")
		}
	})

	t.Run("legacy container without label uses one-direction fallback", func(t *testing.T) {
		t.Setenv("KEEP_KEY", "same")
		t.Setenv("NEW_KEY", "added-val")
		t.Setenv("UNSET_KEY", "")

		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:same",
			Env: map[string]string{
				"KEEP_KEY":  "same",
				"UNSET_KEY": "from-image", // must NOT be flagged on legacy container
				"EDITOR":    "nvim",
			},
			Labels: map[string]string{},
		}
		d := checkContainerDrift(projectDir, st, "sha256:same")
		if len(d.RemovedEnv) != 0 {
			t.Errorf("legacy fallback must not flag removed vars, got: %v", d.RemovedEnv)
		}
		if d.FormatEnvSummary() != "added: NEW_KEY" {
			t.Errorf("got %q, want %q", d.FormatEnvSummary(), "added: NEW_KEY")
		}
	})

	t.Run("detects added, removed, and changed keys from global and project env files without leaking values", func(t *testing.T) {
		tmpHome2 := t.TempDir()
		t.Setenv("HOME", tmpHome2)

		globalEnvPath := filepath.Join(tmpHome2, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(globalEnvPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(globalEnvPath, []byte(
			"GLOBAL_CHANGED=new-global-secret-xyz\nGLOBAL_ADDED=brand-new-global-abc\nSHARED_KEY=global-val\n",
		), 0600); err != nil {
			t.Fatal(err)
		}

		projDir2 := filepath.Join(t.TempDir(), "env-drift-app")
		projEnvPath := filepath.Join(projDir2, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(projEnvPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(projEnvPath, []byte(
			"SHARED_KEY=project-override-secret-999\nPROJ_ADDED=project-new-secret-888\n",
		), 0600); err != nil {
			t.Fatal(err)
		}

		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:same",
			Env: map[string]string{
				"GLOBAL_CHANGED": "old-global-secret-111",
				"SHARED_KEY":     "global-val",
				"REMOVED_SECRET": "old-removed-secret-222",
			},
			Labels: map[string]string{
				runtime.PassthroughEnvLabel: "GLOBAL_CHANGED,REMOVED_SECRET,SHARED_KEY",
			},
		}

		d := checkContainerDrift(projDir2, st, "sha256:same")
		if !d.HasEnvDrift() {
			t.Fatal("expected env drift to be detected")
		}
		summary := d.FormatEnvSummary()
		if !strings.Contains(summary, "added: GLOBAL_ADDED, PROJ_ADDED") ||
			!strings.Contains(summary, "removed: REMOVED_SECRET") ||
			!strings.Contains(summary, "changed: GLOBAL_CHANGED, SHARED_KEY") {
			t.Errorf("unexpected env drift summary: %q", summary)
		}
		for _, secret := range []string{
			"new-global-secret-xyz",
			"brand-new-global-abc",
			"project-override-secret-999",
			"project-new-secret-888",
			"old-global-secret-111",
			"old-removed-secret-222",
		} {
			if strings.Contains(summary, secret) {
				t.Errorf("env drift summary leaked secret %q: %q", secret, summary)
			}
		}
	})

	t.Run("exempts -e CLI overrides stamped in CLIEnvLabel from permanent drift warnings", func(t *testing.T) {
		tmpHome3 := t.TempDir()
		t.Setenv("HOME", tmpHome3)

		globalEnvPath := filepath.Join(tmpHome3, ".glovebox", "env")
		if err := os.MkdirAll(filepath.Dir(globalEnvPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(globalEnvPath, []byte("REAL_KEY=file-val\nOTHER_KEY=new-file-val\n"), 0600); err != nil {
			t.Fatal(err)
		}

		projDir3 := filepath.Join(t.TempDir(), "cli-exempt-app")
		// Container was created with `-e REAL_KEY=cli-override -e ONE_OFF=temp`
		st := &runtime.ContainerState{
			Exists:      true,
			ImageDigest: "sha256:same",
			Env: map[string]string{
				"REAL_KEY":  "cli-override",
				"ONE_OFF":   "temp",
				"OTHER_KEY": "old-file-val",
			},
			Labels: map[string]string{
				runtime.PassthroughEnvLabel: "ONE_OFF,OTHER_KEY,REAL_KEY",
				runtime.CLIEnvLabel:         "ONE_OFF,REAL_KEY",
			},
		}

		d := checkContainerDrift(projDir3, st, "sha256:same")
		if len(d.AddedEnv) != 0 || len(d.RemovedEnv) != 0 {
			t.Errorf("expected no added/removed drift for exempted -e keys, got added=%v removed=%v", d.AddedEnv, d.RemovedEnv)
		}
		if d.FormatEnvSummary() != "changed: OTHER_KEY" {
			t.Errorf("expected only non-CLI OTHER_KEY drift, got %q", d.FormatEnvSummary())
		}

		// When OTHER_KEY matches, container has zero drift despite -e overrides
		st.Env["OTHER_KEY"] = "new-file-val"
		dClean := checkContainerDrift(projDir3, st, "sha256:same")
		if dClean.HasEnvDrift() {
			t.Errorf("expected no drift when only -e overrides differ, got %q", dClean.FormatEnvSummary())
		}
	})
}
