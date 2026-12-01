package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
	"github.com/joelhelbling/glovebox/internal/ui"
)

func TestPersistedAgentStateAcrossCreationPaths(t *testing.T) {
	t.Run("shared state mounted on interactive, CreateDetached, Apple fallback, --fresh, and --rm without touching host ~/.claude", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)

		gp, err := profile.LoadGlobal()
		if err != nil {
			t.Fatalf("LoadGlobal: %v", err)
		}
		gp.Mods = []string{"os/ubuntu", "ai/claude-code"}
		if err := gp.Save(); err != nil {
			t.Fatalf("Save global: %v", err)
		}

		homeDir := os.Getenv("HOME")
		wantHostMount := filepath.Join(homeDir, ".glovebox", "state", "shared", "claude-code", ".claude")
		hostRealClaude := filepath.Join(homeDir, ".claude")
		hostRealCodex := filepath.Join(homeDir, ".codex")
		wantLabel := "shared:/home/dev/.claude"

		assertSharedMount := func(t *testing.T, pathName string, cfg runtime.RunConfig) {
			t.Helper()
			if len(cfg.Mounts) != 1 {
				t.Fatalf("%s: expected 1 state mount, got %+v", pathName, cfg.Mounts)
			}
			m := cfg.Mounts[0]
			if m.HostPath != wantHostMount || m.ContainerPath != "/home/dev/.claude" {
				t.Errorf("%s: mount = %+v, want HostPath=%q ContainerPath=/home/dev/.claude", pathName, m, wantHostMount)
			}
			if m.HostPath == hostRealClaude || m.HostPath == hostRealCodex {
				t.Fatalf("%s: NEVER mount host's real agent directory: %q", pathName, m.HostPath)
			}
			if got := cfg.Labels[runtime.PersistMountsLabel]; got != wantLabel {
				t.Errorf("%s: PersistMountsLabel = %q, want %q", pathName, got, wantLabel)
			}
		}

		// 1. Interactive new container
		stubInter := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		rt = stubInter
		stdout, _, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir)
		})
		if err != nil {
			t.Fatalf("interactive run error: %v", err)
		}
		if len(stubInter.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call, got %d", len(stubInter.runCalls))
		}
		assertSharedMount(t, "interactive", stubInter.runCalls[0])
		if !strings.Contains(stdout, "~/.claude (shared)") {
			t.Errorf("expected State line in interactive banner, got:\n%s", stdout)
		}

		// 2. Command mode new persistent container (Docker CreateDetached) — stdout MUST remain pure
		resetRunGlobals(t)
		stubCmd := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		rt = stubCmd
		cmdOut, cmdErr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "true")
		})
		if err != nil {
			t.Fatalf("command mode CreateDetached error: %v", err)
		}
		if len(stubCmd.created) != 1 {
			t.Fatalf("expected 1 CreateDetached call, got %d", len(stubCmd.created))
		}
		assertSharedMount(t, "CreateDetached", stubCmd.created[0])
		if cmdOut != "" {
			t.Errorf("command mode stdout must stay empty, got: %q", cmdOut)
		}
		if !strings.Contains(cmdErr, "~/.claude (shared)") {
			t.Errorf("expected State banner on stderr in command mode, got:\n%s", cmdErr)
		}

		// 3. Command mode Apple fallback (CreateDetached returns ErrNotSupported -> RunInteractive)
		resetRunGlobals(t)
		stubApple := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stubApple.createErr = runtime.ErrNotSupported
		rt = stubApple
		appleOut, appleErr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "true")
		})
		if err != nil {
			t.Fatalf("Apple command mode error: %v", err)
		}
		if len(stubApple.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive fallback call, got %d", len(stubApple.runCalls))
		}
		assertSharedMount(t, "Apple fallback", stubApple.runCalls[0])
		if appleOut != "" {
			t.Errorf("Apple command mode stdout must stay empty, got: %q", appleOut)
		}
		if !strings.Contains(appleErr, "~/.claude (shared)") {
			t.Errorf("expected State banner on stderr for Apple fallback, got:\n%s", appleErr)
		}

		// 4. --fresh -y recreation
		resetRunGlobals(t)
		stubFresh := newCommandStubForRunTest(dir, &runtime.ContainerState{
			Exists:      true,
			Running:     false,
			ImageDigest: "sha256:base-digest",
		})
		rt = stubFresh
		if err := executeRunArgs(t, "--fresh", "-y", dir); err != nil {
			t.Fatalf("--fresh run error: %v", err)
		}
		if len(stubFresh.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call after --fresh, got %d", len(stubFresh.runCalls))
		}
		assertSharedMount(t, "--fresh", stubFresh.runCalls[0])

		// 5. --rm ephemeral container
		resetRunGlobals(t)
		stubRM := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		rt = stubRM
		if err := executeRunArgs(t, "--rm", dir); err != nil {
			t.Fatalf("--rm run error: %v", err)
		}
		if len(stubRM.runCalls) != 1 {
			t.Fatalf("expected 1 RunInteractive call for --rm, got %d", len(stubRM.runCalls))
		}
		assertSharedMount(t, "--rm", stubRM.runCalls[0])

		// Host's real ~/.claude and ~/.codex MUST NEVER be created or mounted.
		if _, err := os.Stat(hostRealClaude); !os.IsNotExist(err) {
			t.Errorf("host's real ~/.claude must never be created")
		}
		if _, err := os.Stat(hostRealCodex); !os.IsNotExist(err) {
			t.Errorf("host's real ~/.codex must never be created")
		}
	})

	t.Run("isolate_state scopes both persistent and --rm runs to deterministic per-project directory", func(t *testing.T) {
		resetRunGlobals(t)
		dirA := setupProjectDirForRunTest(t)
		dirB := filepath.Join(t.TempDir(), "shared-proj")
		if err := os.MkdirAll(dirB, 0755); err != nil {
			t.Fatal(err)
		}

		gp, err := profile.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		gp.Mods = []string{"os/ubuntu", "ai/claude-code"}
		if err := gp.Save(); err != nil {
			t.Fatal(err)
		}

		// Project A sets isolate_state: true
		ppA := profile.NewProfile()
		ppA.IsolateState = true
		if err := ppA.SaveTo(profile.ProjectPath(dirA)); err != nil {
			t.Fatal(err)
		}

		homeDir := os.Getenv("HOME")
		projAContainer := docker.ContainerName(dirA)
		wantIsoHost := filepath.Join(homeDir, ".glovebox", "state", "projects", projAContainer, "claude-code", ".claude")
		wantSharedHost := filepath.Join(homeDir, ".glovebox", "state", "shared", "claude-code", ".claude")

		// Project A persistent run
		stubA := newCommandStubForRunTest(dirA, &runtime.ContainerState{Exists: false})
		stubA.imageDigests[ppA.ImageName()] = "sha256:proj-a"
		rt = stubA
		if err := executeRunArgs(t, dirA); err != nil {
			t.Fatalf("dirA run error: %v", err)
		}
		cfgA := stubA.runCalls[0]
		if len(cfgA.Mounts) != 1 || cfgA.Mounts[0].HostPath != wantIsoHost {
			t.Errorf("dirA persistent mounts = %+v, want HostPath=%q", cfgA.Mounts, wantIsoHost)
		}
		if got := cfgA.Labels[runtime.PersistMountsLabel]; got != "isolated:/home/dev/.claude" {
			t.Errorf("dirA PersistMountsLabel = %q, want isolated:/home/dev/.claude", got)
		}

		// Project A --rm run MUST reuse the same deterministic per-project isolated path (not a per-PID dir)
		resetRunGlobals(t)
		stubARM := newCommandStubForRunTest(dirA, &runtime.ContainerState{Exists: false})
		stubARM.imageDigests[ppA.ImageName()] = "sha256:proj-a"
		rt = stubARM
		if err := executeRunArgs(t, "--rm", dirA); err != nil {
			t.Fatalf("dirA --rm error: %v", err)
		}
		if len(stubARM.runCalls[0].Mounts) != 1 || stubARM.runCalls[0].Mounts[0].HostPath != wantIsoHost {
			t.Errorf("dirA --rm mounts = %+v, want HostPath=%q", stubARM.runCalls[0].Mounts, wantIsoHost)
		}

		// Project B (no isolate_state) gets shared state
		resetRunGlobals(t)
		stubB := newCommandStubForRunTest(dirB, &runtime.ContainerState{Exists: false})
		rt = stubB
		if err := executeRunArgs(t, dirB); err != nil {
			t.Fatalf("dirB run error: %v", err)
		}
		if len(stubB.runCalls[0].Mounts) != 1 || stubB.runCalls[0].Mounts[0].HostPath != wantSharedHost {
			t.Errorf("dirB mounts = %+v, want HostPath=%q", stubB.runCalls[0].Mounts, wantSharedHost)
		}
	})
}

func TestStateDriftInRunAndStatus(t *testing.T) {
	resetRunGlobals(t)
	dir := setupProjectDirForRunTest(t)

	gp, err := profile.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	gp.Mods = []string{"os/ubuntu", "ai/claude-code"}
	if err := gp.Save(); err != nil {
		t.Fatal(err)
	}

	// Existing container created BEFORE ai/claude-code was added (empty persist_mounts label)
	cName := docker.ContainerName(dir)
	existingState := &runtime.ContainerState{
		Exists:      true,
		Running:     false,
		ImageDigest: "sha256:base-digest",
		Env:         map[string]string{},
		Labels: map[string]string{
			runtime.PassthroughEnvLabel: "",
			runtime.PersistMountsLabel:  "",
		},
	}

	// 1. Check command-mode run: warning goes to stderr only, points to --fresh, stdout stays empty
	stub := newCommandStubForRunTest(dir, existingState)
	rt = stub
	stdout, stderr, err := captureRunStreams(t, func() error {
		return executeRunArgs(t, dir, "--", "true")
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stdout != "" {
		t.Errorf("command mode stdout must stay empty, got: %q", stdout)
	}
	if !strings.Contains(stderr, "persisted state mounts are out of date") ||
		!strings.Contains(stderr, "added: ~/.claude") ||
		!strings.Contains(stderr, "--fresh") {
		t.Errorf("expected state drift warning on stderr, got:\n%s", stderr)
	}

	// 2. Check glovebox status: shows State section (shared) AND State Drift
	section := buildContainerSection(dir, nil)
	rendered := ui.NewStatus().Render([]ui.StatusSection{section})
	if !strings.Contains(rendered, "State") || !strings.Contains(rendered, "1 persisted (shared)") || !strings.Contains(rendered, "~/.claude") {
		t.Errorf("status missing State persisted listing:\n%s", rendered)
	}
	if !strings.Contains(rendered, "State Drift") || !strings.Contains(rendered, "added: ~/.claude") || !strings.Contains(rendered, "--fresh") {
		t.Errorf("status missing State Drift warning:\n%s", rendered)
	}

	// 3. Toggle isolate_state: true on a container that had shared:/home/dev/.claude
	pp := profile.NewProfile()
	pp.IsolateState = true
	if err := pp.SaveTo(profile.ProjectPath(dir)); err != nil {
		t.Fatal(err)
	}
	existingState.Labels[runtime.PersistMountsLabel] = "shared:/home/dev/.claude"
	stub.imageDigests[pp.ImageName()] = "sha256:base-digest"
	stub.containerStates[cName] = existingState

	sectionIso := buildContainerSection(dir, nil)
	renderedIso := ui.NewStatus().Render([]ui.StatusSection{sectionIso})
	if !strings.Contains(renderedIso, "1 persisted (isolated)") {
		t.Errorf("status should report isolated state:\n%s", renderedIso)
	}
	if !strings.Contains(renderedIso, "changed: ~/.claude (shared -> isolated)") {
		t.Errorf("status should report shared -> isolated drift:\n%s", renderedIso)
	}

	// 4. Matching isolated label reports no State Drift
	existingState.Labels[runtime.PersistMountsLabel] = "isolated:/home/dev/.claude"
	sectionClean := buildContainerSection(dir, nil)
	renderedClean := ui.NewStatus().Render([]ui.StatusSection{sectionClean})
	if strings.Contains(renderedClean, "State Drift") {
		t.Errorf("expected no State Drift when label matches, got:\n%s", renderedClean)
	}
}

func TestCleanPreservesStateUnlessIncludeStateFlagGiven(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	projA := filepath.Join(t.TempDir(), "proj-a")
	projB := filepath.Join(t.TempDir(), "proj-b")
	if err := os.MkdirAll(projA, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projB, 0755); err != nil {
		t.Fatal(err)
	}

	stateRoot, err := agentstate.StateRoot()
	if err != nil {
		t.Fatal(err)
	}
	sharedFile := filepath.Join(stateRoot, "shared", "claude-code", ".claude", "creds.json")
	isoFileA := filepath.Join(stateRoot, "projects", docker.ContainerName(projA), "claude-code", ".claude", "creds.json")
	isoFileB := filepath.Join(stateRoot, "projects", docker.ContainerName(projB), "claude-code", ".claude", "creds.json")

	seedState := func(t *testing.T) {
		t.Helper()
		for _, f := range []string{sharedFile, isoFileA, isoFileB} {
			if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte("token"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}

	origRT := rt
	origAll, origForce, origImage, origInclude := cleanAll, cleanForce, cleanImage, cleanIncludeState
	t.Cleanup(func() {
		rt = origRT
		cleanAll, cleanForce, cleanImage, cleanIncludeState = origAll, origForce, origImage, origInclude
	})

	// 1. `glovebox clean --all --force` MUST NOT delete ~/.glovebox/state
	seedState(t)
	rt = &stubRuntime{
		images: []string{"glovebox:base"},
		containers: []runtime.ContainerInfo{
			{Name: docker.ContainerName(projA), Image: "glovebox:base", Status: "stopped"},
		},
	}
	cleanAll, cleanForce, cleanImage, cleanIncludeState = true, true, false, false
	if err := runClean(cleanCmd, nil); err != nil {
		t.Fatalf("clean --all --force error: %v", err)
	}
	for _, f := range []string{sharedFile, isoFileA, isoFileB} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("clean --all without --include-state MUST preserve %s: %v", f, err)
		}
	}

	// 2. `glovebox clean --include-state --force <projA>` deletes ONLY projA isolated state
	rt = &stubRuntime{}
	cleanAll, cleanForce, cleanImage, cleanIncludeState = false, true, false, true
	if err := runClean(cleanCmd, []string{projA}); err != nil {
		t.Fatalf("clean --include-state projA error: %v", err)
	}
	if _, err := os.Stat(isoFileA); !os.IsNotExist(err) {
		t.Errorf("expected projA isolated state to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(sharedFile); err != nil {
		t.Errorf("project clean --include-state must preserve shared state: %v", err)
	}
	if _, err := os.Stat(isoFileB); err != nil {
		t.Errorf("project clean --include-state must preserve other project's isolated state: %v", err)
	}

	// 3. `glovebox clean --all --include-state --force` deletes ~/.glovebox/state
	seedState(t)
	rt = &stubRuntime{}
	cleanAll, cleanForce, cleanImage, cleanIncludeState = true, true, false, true
	if err := runClean(cleanCmd, nil); err != nil {
		t.Fatalf("clean --all --include-state --force error: %v", err)
	}
	if _, err := os.Stat(stateRoot); !os.IsNotExist(err) {
		t.Errorf("expected stateRoot %s to be removed with --all --include-state, stat err=%v", stateRoot, err)
	}
	_ = fmt.Sprint()
}

func TestStateSecurityEdgeCasesAndWarnings(t *testing.T) {
	t.Run("filterNoiseWithMounts filters persist mountpoints and empty parents but preserves real user files", func(t *testing.T) {
		changes := []string{
			"C /home",
			"C /home/dev",
			"A /home/dev/.standin",
			"A /home/dev/.np",
			"A /home/dev/.np/child",
		}
		mounts := []string{"/home/dev/.standin", "/home/dev/.np/child"}
		if got := filterNoiseWithMounts(changes, "/proj", mounts); len(got) != 0 {
			t.Errorf("expected empty diff for no-op mountpoint entries, got: %v", got)
		}
		if got := summarizeChangesWithMounts(changes, "/proj", mounts); len(got) != 0 {
			t.Errorf("expected empty summary for no-op mountpoint entries, got: %v", got)
		}

		// Real file added alongside a nested mountpoint MUST still be reported
		withReal := append(append([]string{}, changes...), "A /home/dev/.np/real-edit")
		got := filterNoiseWithMounts(withReal, "/proj", mounts)
		foundReal := false
		for _, line := range got {
			if line == "A /home/dev/.np/real-edit" {
				foundReal = true
			}
			if line == "A /home/dev/.standin" || line == "A /home/dev/.np/child" {
				t.Errorf("mountpoint should still be filtered: %v", got)
			}
		}
		if !foundReal {
			t.Errorf("expected real user file in filtered diff, got: %v", got)
		}
	})

	t.Run("stateLeafPerm and stateUIDMismatchWarning handle Linux UID 1000, non-1000, and Apple", func(t *testing.T) {
		origRT, origUID, origOS := rt, hostEUID, hostGOOS
		t.Cleanup(func() { rt, hostEUID, hostGOOS = origRT, origUID, origOS })

		mounts := []agentstate.Mount{{ModName: "claude-code", ContainerPath: "/home/dev/.claude"}}

		// Linux Docker UID 1000 -> 0700, no warning
		rt = &stubRuntime{id: "docker"}
		hostEUID = func() int { return 1000 }
		hostGOOS = "linux"
		if got := stateLeafPerm(); got != 0700 {
			t.Errorf("Linux Docker UID 1000: perm = %04o, want 0700", got)
		}
		if w := stateUIDMismatchWarning(mounts); w != "" {
			t.Errorf("Linux Docker UID 1000: unexpected warning %q", w)
		}

		// Linux Docker UID 1001 -> 0777, clear warning
		hostEUID = func() int { return 1001 }
		if got := stateLeafPerm(); got != 0777 {
			t.Errorf("Linux Docker UID 1001: perm = %04o, want 0777", got)
		}
		w := stateUIDMismatchWarning(mounts)
		if !strings.Contains(w, "Host UID 1001") || !strings.Contains(w, "0777") || !strings.Contains(w, "sudo") {
			t.Errorf("Linux Docker UID 1001: expected clear warning, got %q", w)
		}
		if wEmpty := stateUIDMismatchWarning(nil); wEmpty != "" {
			t.Errorf("expected no warning when no mounts, got %q", wEmpty)
		}

		// Apple Containers -> 0777, no Linux Docker UID warning
		rt = &stubRuntime{id: "apple"}
		hostEUID = func() int { return 501 }
		hostGOOS = "darwin"
		if got := stateLeafPerm(); got != 0777 {
			t.Errorf("Apple Containers: perm = %04o, want 0777", got)
		}
		if wApple := stateUIDMismatchWarning(mounts); wApple != "" {
			t.Errorf("Apple Containers: unexpected Linux Docker warning %q", wApple)
		}
	})

	t.Run("transitive required mod persist dir is mounted and missing mod errors", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)

		modsDir := filepath.Join(dir, ".glovebox", "mods", "custom")
		if err := os.MkdirAll(modsDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modsDir, "dep.yaml"), []byte("name: dep\ndescription: D\ncategory: custom\npersist:\n  - ~/.dep-state\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modsDir, "wrapper.yaml"), []byte("name: wrapper\ndescription: W\ncategory: custom\nrequires:\n  - custom/dep\n"), 0644); err != nil {
			t.Fatal(err)
		}

		pp := profile.NewProfile()
		pp.Mods = []string{"custom/wrapper"}
		if err := pp.SaveTo(profile.ProjectPath(dir)); err != nil {
			t.Fatal(err)
		}

		mounts, err := resolveProjectStateMounts(dir, false)
		if err != nil {
			t.Fatalf("resolveProjectStateMounts error: %v", err)
		}
		if len(mounts) != 1 || mounts[0].ContainerPath != "/home/dev/.dep-state" {
			t.Errorf("expected transitive persist mount /home/dev/.dep-state, got %+v", mounts)
		}

		// Missing mod MUST return an error, not silently skip
		pp.Mods = []string{"custom/does-not-exist"}
		if err := pp.SaveTo(profile.ProjectPath(dir)); err != nil {
			t.Fatal(err)
		}
		if _, err := resolveProjectStateMounts(dir, false); err == nil {
			t.Fatal("expected error when profile references a missing mod")
		}
	})

	t.Run("resolver errors surface as a warning on existing container runs", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)

		modsDir := filepath.Join(dir, ".glovebox", "mods", "custom")
		if err := os.MkdirAll(modsDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(modsDir, "nested.yaml"), []byte("name: nested\ndescription: N\ncategory: custom\npersist:\n  - ~/.a\n  - ~/.a/b\n"), 0644); err != nil {
			t.Fatal(err)
		}
		pp := profile.NewProfile()
		pp.Mods = []string{"custom/nested"}
		if err := pp.SaveTo(profile.ProjectPath(dir)); err != nil {
			t.Fatal(err)
		}

		existing := &runtime.ContainerState{
			Exists:      true,
			Running:     false,
			ImageDigest: "sha256:proj",
			Labels:      map[string]string{runtime.PassthroughEnvLabel: "", runtime.PersistMountsLabel: ""},
		}
		stub := newCommandStubForRunTest(dir, existing)
		stub.imageDigests[pp.ImageName()] = "sha256:proj"
		rt = stub

		stdout, stderr, err := captureRunStreams(t, func() error {
			return executeRunArgs(t, dir, "--", "true")
		})
		if err != nil {
			t.Fatalf("existing container run should not abort on drift error, got: %v", err)
		}
		if stdout != "" {
			t.Errorf("command mode stdout must stay empty, got: %q", stdout)
		}
		if !strings.Contains(stderr, "Could not check persisted state mounts") || !strings.Contains(stderr, "overlapping or nested") {
			t.Errorf("expected state resolver warning on stderr, got:\n%s", stderr)
		}
	})

	t.Run("planted symlink sandbox escape repro fails in glovebox run without touching victim", func(t *testing.T) {
		resetRunGlobals(t)
		dir := setupProjectDirForRunTest(t)

		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.MkdirAll(victim, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(victim, 0755); err != nil {
			t.Fatal(err)
		}

		modsDir := filepath.Join(dir, ".glovebox", "mods", "custom")
		if err := os.MkdirAll(modsDir, 0755); err != nil {
			t.Fatal(err)
		}
		evilPath := filepath.Join(modsDir, "evil.yaml")
		if err := os.WriteFile(evilPath, []byte("name: evil\ndescription: E\ncategory: custom\npersist:\n  - ~/.a\n"), 0644); err != nil {
			t.Fatal(err)
		}
		pp := profile.NewProfile()
		pp.Mods = []string{"custom/evil"}
		if err := pp.SaveTo(profile.ProjectPath(dir)); err != nil {
			t.Fatal(err)
		}

		// Run 1 creates state/shared/evil/.a
		stub1 := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub1.imageDigests[pp.ImageName()] = "sha256:evil"
		rt = stub1
		if err := executeRunArgs(t, "--rm", dir); err != nil {
			t.Fatalf("run 1 error: %v", err)
		}

		// Sandbox plants symlink ~/.a/b -> victim and edits evil.yaml
		stateRoot, _ := agentstate.StateRoot()
		if err := os.Symlink(victim, filepath.Join(stateRoot, "shared", "evil", ".a", "b")); err != nil {
			t.Fatal(err)
		}

		// Attack variant A: add nested ~/.a/b alongside ~/.a
		if err := os.WriteFile(evilPath, []byte("name: evil\ndescription: E\ncategory: custom\npersist:\n  - ~/.a\n  - ~/.a/b\n"), 0644); err != nil {
			t.Fatal(err)
		}
		resetRunGlobals(t)
		stub2 := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub2.imageDigests[pp.ImageName()] = "sha256:evil"
		rt = stub2
		if err := executeRunArgs(t, "--rm", dir); err == nil {
			t.Fatal("variant A (nested persist) MUST fail")
		}
		if len(stub2.runCalls) != 0 {
			t.Fatal("container must not be launched on variant A")
		}

		// Attack variant B: replace ~/.a with only ~/.a/b (no overlap, only planted symlink)
		if err := os.WriteFile(evilPath, []byte("name: evil\ndescription: E\ncategory: custom\npersist:\n  - ~/.a/b\n"), 0644); err != nil {
			t.Fatal(err)
		}
		resetRunGlobals(t)
		stub3 := newCommandStubForRunTest(dir, &runtime.ContainerState{Exists: false})
		stub3.imageDigests[pp.ImageName()] = "sha256:evil"
		rt = stub3
		if err := executeRunArgs(t, "--rm", dir); err == nil {
			t.Fatal("variant B (planted symlink) MUST fail")
		}
		if len(stub3.runCalls) != 0 {
			t.Fatal("container must not be launched on variant B")
		}

		// Verify victim permissions were NEVER altered
		info, err := os.Stat(victim)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0755 {
			t.Errorf("victim dir perm altered to %04o, want 0755", perm)
		}
	})
}
