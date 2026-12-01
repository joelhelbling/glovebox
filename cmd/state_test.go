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
		wantHostMount := filepath.Join(homeDir, ".glovebox", "state", "claude-code", ".claude")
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
		wantSharedHost := filepath.Join(homeDir, ".glovebox", "state", "claude-code", ".claude")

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
	sharedFile := filepath.Join(stateRoot, "claude-code", ".claude", "creds.json")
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
