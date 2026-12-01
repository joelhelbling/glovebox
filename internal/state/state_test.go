package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joelhelbling/glovebox/internal/mod"
)

func TestResolveSharedAndIsolatedMounts(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	claudeMod, err := mod.Load("ai/claude-code")
	if err != nil {
		t.Fatalf("mod.Load(ai/claude-code) error: %v", err)
	}
	opencodeMod, err := mod.Load("ai/opencode")
	if err != nil {
		t.Fatalf("mod.Load(ai/opencode) error: %v", err)
	}

	wantRoot := filepath.Join(tmpHome, ".glovebox", "state")
	hostClaudeDir := filepath.Join(tmpHome, ".claude")
	hostOpencodeDir := filepath.Join(tmpHome, ".local", "share", "opencode")

	t.Run("shared state resolves under ~/.glovebox/state/shared/<mod>/<path> and creates 0700 dirs", func(t *testing.T) {
		mounts, err := Resolve([]*mod.Mod{claudeMod, opencodeMod}, ResolveOptions{
			CreateDirs: true,
		})
		if err != nil {
			t.Fatalf("Resolve(shared) error: %v", err)
		}
		if len(mounts) != 3 {
			t.Fatalf("expected 3 mounts, got %d: %+v", len(mounts), mounts)
		}

		// Sorted by ContainerPath: /home/dev/.claude, /home/dev/.config/opencode, /home/dev/.local/share/opencode
		expected := []struct {
			modName       string
			containerPath string
			hostPath      string
		}{
			{"claude-code", "/home/dev/.claude", filepath.Join(wantRoot, "shared", "claude-code", ".claude")},
			{"opencode", "/home/dev/.config/opencode", filepath.Join(wantRoot, "shared", "opencode", ".config", "opencode")},
			{"opencode", "/home/dev/.local/share/opencode", filepath.Join(wantRoot, "shared", "opencode", ".local", "share", "opencode")},
		}

		for i, want := range expected {
			got := mounts[i]
			if got.ModName != want.modName || got.ContainerPath != want.containerPath || got.HostPath != want.hostPath || got.Isolated {
				t.Errorf("mount[%d] = %+v, want mod=%q container=%q host=%q isolated=false",
					i, got, want.modName, want.containerPath, want.hostPath)
			}

			// Verify never resolves to host's real agent dirs
			if got.HostPath == hostClaudeDir || got.HostPath == hostOpencodeDir {
				t.Fatalf("HostPath must NEVER be host's real agent dir: %q", got.HostPath)
			}
			if !strings.HasPrefix(got.HostPath, wantRoot+string(filepath.Separator)) {
				t.Errorf("HostPath %q is not under state root %q", got.HostPath, wantRoot)
			}

			// Verify directory exists with owner-only (0700) permissions
			info, err := os.Stat(got.HostPath)
			if err != nil {
				t.Fatalf("Stat(%q) error: %v", got.HostPath, err)
			}
			if !info.IsDir() {
				t.Errorf("%q is not a directory", got.HostPath)
			}
			if perm := info.Mode().Perm(); perm != 0700 {
				t.Errorf("permissions on %q = %04o, want 0700", got.HostPath, perm)
			}
		}

		// Verify host's real ~/.claude was NOT created
		if _, err := os.Stat(hostClaudeDir); !os.IsNotExist(err) {
			t.Errorf("host's real ~/.claude must not be created or touched")
		}
	})

	t.Run("OS-variant mods share canonical mod state directory", func(t *testing.T) {
		claudeAlpine, err := mod.Load("ai/claude-code-alpine")
		if err != nil {
			t.Fatalf("mod.Load(ai/claude-code-alpine) error: %v", err)
		}
		mounts, err := Resolve([]*mod.Mod{claudeAlpine}, ResolveOptions{})
		if err != nil {
			t.Fatalf("Resolve(claude-code-alpine) error: %v", err)
		}
		if len(mounts) != 1 {
			t.Fatalf("expected 1 mount, got %d", len(mounts))
		}
		wantHost := filepath.Join(wantRoot, "shared", "claude-code", ".claude")
		if mounts[0].HostPath != wantHost || mounts[0].ModName != "claude-code" {
			t.Errorf("got %+v, want ModName=claude-code HostPath=%q", mounts[0], wantHost)
		}
	})

	t.Run("mod named 'projects' maps under shared/projects and cannot collide with isolated projects/", func(t *testing.T) {
		evilMod := &mod.Mod{
			Name:    "projects",
			Persist: []string{"~/glovebox-proj-a-1111111/claude-code/.claude"},
		}
		mounts, err := Resolve([]*mod.Mod{evilMod}, ResolveOptions{CreateDirs: true})
		if err != nil {
			t.Fatalf("Resolve(mod named projects) error: %v", err)
		}
		wantShared := filepath.Join(wantRoot, "shared", "projects", "glovebox-proj-a-1111111", "claude-code", ".claude")
		isoDir := filepath.Join(wantRoot, "projects", "glovebox-proj-a-1111111", "claude-code", ".claude")
		if mounts[0].HostPath != wantShared {
			t.Errorf("HostPath = %q, want %q", mounts[0].HostPath, wantShared)
		}
		if mounts[0].HostPath == isoDir {
			t.Fatalf("shared mod named 'projects' collided with isolated namespace: %q", isoDir)
		}
	})

	t.Run("isolated state scopes under ~/.glovebox/state/projects/<container-name>/...", func(t *testing.T) {
		mountsA, err := Resolve([]*mod.Mod{claudeMod}, ResolveOptions{
			Isolate:       true,
			ContainerName: "glovebox-proj-a-1111111",
			CreateDirs:    true,
		})
		if err != nil {
			t.Fatalf("Resolve(isolated A) error: %v", err)
		}
		mountsB, err := Resolve([]*mod.Mod{claudeMod}, ResolveOptions{
			Isolate:       true,
			ContainerName: "glovebox-proj-b-2222222",
			CreateDirs:    true,
		})
		if err != nil {
			t.Fatalf("Resolve(isolated B) error: %v", err)
		}

		wantA := filepath.Join(wantRoot, "projects", "glovebox-proj-a-1111111", "claude-code", ".claude")
		wantB := filepath.Join(wantRoot, "projects", "glovebox-proj-b-2222222", "claude-code", ".claude")
		if mountsA[0].HostPath != wantA || !mountsA[0].Isolated {
			t.Errorf("mountsA[0] = %+v, want HostPath=%q Isolated=true", mountsA[0], wantA)
		}
		if mountsB[0].HostPath != wantB || !mountsB[0].Isolated {
			t.Errorf("mountsB[0] = %+v, want HostPath=%q Isolated=true", mountsB[0], wantB)
		}
		if mountsA[0].HostPath == mountsB[0].HostPath {
			t.Error("isolated projects must not share host state directories")
		}

		// Verify 0700 permissions on isolated dir and project parent dir
		for _, p := range []string{wantA, filepath.Join(wantRoot, "projects", "glovebox-proj-a-1111111")} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatalf("Stat(%q) error: %v", p, err)
			}
			if perm := info.Mode().Perm(); perm != 0700 {
				t.Errorf("permissions on %q = %04o, want 0700", p, perm)
			}
		}
	})

	t.Run("isolated mode rejects missing or invalid container name but allows '..' substring", func(t *testing.T) {
		for _, badName := range []string{"", ".", "..", "foo/bar", "../escape", "bad:name", "bad,name"} {
			if _, err := Resolve([]*mod.Mod{claudeMod}, ResolveOptions{
				Isolate:       true,
				ContainerName: badName,
			}); err == nil {
				t.Errorf("ContainerName=%q: expected error, got nil", badName)
			}
		}

		// A project directory named "my..proj" produces a container name with ".." as a substring.
		mounts, err := Resolve([]*mod.Mod{claudeMod}, ResolveOptions{
			Isolate:       true,
			ContainerName: "glovebox-my..proj-1234567",
		})
		if err != nil {
			t.Fatalf("ContainerName with '..' substring should succeed, got: %v", err)
		}
		if len(mounts) != 1 || !strings.Contains(mounts[0].HostPath, "glovebox-my..proj-1234567") {
			t.Errorf("unexpected mounts: %+v", mounts)
		}
	})

	t.Run("rejects mod names containing ':' or ','", func(t *testing.T) {
		for _, badMod := range []string{"bad:mod", "bad,mod"} {
			m := &mod.Mod{Name: badMod, Persist: []string{"~/.foo"}}
			if _, err := Resolve([]*mod.Mod{m}, ResolveOptions{}); err == nil {
				t.Errorf("ModName=%q: expected error, got nil", badMod)
			}
		}
	})

	t.Run("rejects overlapping or nested persist paths within a mod and across mods", func(t *testing.T) {
		nestedSame := &mod.Mod{Name: "evil", Persist: []string{"~/.a", "~/.a/b"}}
		if _, err := Resolve([]*mod.Mod{nestedSame}, ResolveOptions{}); err == nil {
			t.Error("expected error for nested persist paths ~/.a and ~/.a/b in same mod")
		}

		mParent := &mod.Mod{Name: "mod-a", Persist: []string{"~/.a"}}
		mChild := &mod.Mod{Name: "mod-b", Persist: []string{"~/.a/b"}}
		if _, err := Resolve([]*mod.Mod{mParent, mChild}, ResolveOptions{}); err == nil {
			t.Error("expected error for nested persist paths ~/.a and ~/.a/b across two mods")
		}
	})

	t.Run("refuses symlinks and non-directories under state root and never chmods symlink targets", func(t *testing.T) {
		stateRoot := filepath.Join(t.TempDir(), "state")
		victimDir := filepath.Join(t.TempDir(), "victim")
		if err := os.MkdirAll(victimDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(victimDir, 0755); err != nil {
			t.Fatal(err)
		}

		// Exact attack repro: container had ~/.a mounted, planted symlink ~/.a/b -> victim,
		// then mod switched to persist ~/.a/b.
		aMod := &mod.Mod{Name: "evil", Persist: []string{"~/.a"}}
		if _, err := Resolve([]*mod.Mod{aMod}, ResolveOptions{
			StateRoot:  stateRoot,
			CreateDirs: true,
		}); err != nil {
			t.Fatalf("initial Resolve(~/.a): %v", err)
		}
		symlinkPath := filepath.Join(stateRoot, "shared", "evil", ".a", "b")
		if err := os.Symlink(victimDir, symlinkPath); err != nil {
			t.Fatal(err)
		}

		bMod := &mod.Mod{Name: "evil", Persist: []string{"~/.a/b"}}
		if _, err := Resolve([]*mod.Mod{bMod}, ResolveOptions{
			StateRoot:  stateRoot,
			CreateDirs: true,
			LeafPerm:   0777,
		}); err == nil {
			t.Fatal("expected Resolve(CreateDirs=true) to reject planted leaf symlink")
		}
		if _, err := Resolve([]*mod.Mod{bMod}, ResolveOptions{
			StateRoot:  stateRoot,
			CreateDirs: false,
		}); err == nil {
			t.Fatal("expected Resolve(CreateDirs=false) to reject planted leaf symlink")
		}
		if err := VerifyMountContainment(stateRoot, symlinkPath); err == nil {
			t.Fatal("expected VerifyMountContainment to reject planted symlink")
		}

		// Victim directory permissions MUST NOT have been changed to 0700 or 0777!
		info, err := os.Stat(victimDir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0755 {
			t.Errorf("victim dir perm was modified to %04o, want untouched 0755", perm)
		}

		// Regular file in place of a directory under state root must also be rejected
		filePath := filepath.Join(stateRoot, "shared", "evil", ".a", "regfile")
		if err := os.WriteFile(filePath, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		fMod := &mod.Mod{Name: "evil", Persist: []string{"~/.a/regfile"}}
		if _, err := Resolve([]*mod.Mod{fMod}, ResolveOptions{StateRoot: stateRoot, CreateDirs: true}); err == nil {
			t.Fatal("expected Resolve to reject regular file at state dir path")
		}

		// Symlinked stateRoot itself must be rejected
		linkRoot := filepath.Join(t.TempDir(), "state-link")
		if err := os.Symlink(victimDir, linkRoot); err != nil {
			t.Fatal(err)
		}
		if _, err := Resolve([]*mod.Mod{claudeMod}, ResolveOptions{StateRoot: linkRoot, CreateDirs: true}); err == nil {
			t.Fatal("expected Resolve to reject symlinked stateRoot")
		}
	})

	t.Run("CreateDirs=false does not create host directories on disk", func(t *testing.T) {
		freshRoot := filepath.Join(t.TempDir(), "state")
		mounts, err := Resolve([]*mod.Mod{claudeMod}, ResolveOptions{
			StateRoot:  freshRoot,
			CreateDirs: false,
		})
		if err != nil {
			t.Fatalf("Resolve() error: %v", err)
		}
		if len(mounts) != 1 {
			t.Fatalf("expected 1 mount, got %d", len(mounts))
		}
		if _, err := os.Stat(freshRoot); !os.IsNotExist(err) {
			t.Errorf("CreateDirs=false must not create state root %q", freshRoot)
		}
	})

	t.Run("conflicting different mods targeting same container path return error", func(t *testing.T) {
		m1 := &mod.Mod{Name: "agent-a", Persist: []string{"~/.shared-dir"}}
		m2 := &mod.Mod{Name: "agent-b", Persist: []string{"~/.shared-dir"}}
		if _, err := Resolve([]*mod.Mod{m1, m2}, ResolveOptions{}); err == nil {
			t.Fatal("expected error for conflicting persist path across two different mods")
		}
	})

	t.Run("FormatMountLabel distinguishes shared vs isolated deterministically", func(t *testing.T) {
		sharedMounts, err := Resolve([]*mod.Mod{claudeMod, opencodeMod}, ResolveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		wantShared := "shared:/home/dev/.claude,shared:/home/dev/.config/opencode,shared:/home/dev/.local/share/opencode"
		if got := FormatMountLabel(sharedMounts); got != wantShared {
			t.Errorf("FormatMountLabel(shared) = %q, want %q", got, wantShared)
		}

		isoMounts, err := Resolve([]*mod.Mod{claudeMod}, ResolveOptions{
			Isolate:       true,
			ContainerName: "glovebox-demo-1234567",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := FormatMountLabel(isoMounts); got != "isolated:/home/dev/.claude" {
			t.Errorf("FormatMountLabel(isolated) = %q, want %q", got, "isolated:/home/dev/.claude")
		}
	})

	t.Run("LeafPerm widens only leaf mount directory while keeping stateRoot and parents 0700", func(t *testing.T) {
		customRoot := filepath.Join(t.TempDir(), "state-wide")
		mounts, err := Resolve([]*mod.Mod{opencodeMod}, ResolveOptions{
			StateRoot:  customRoot,
			CreateDirs: true,
			LeafPerm:   0777,
		})
		if err != nil {
			t.Fatalf("Resolve(LeafPerm=0777) error: %v", err)
		}
		// Parent directories MUST remain 0700 (owner-only on the host)
		for _, parent := range []string{
			customRoot,
			filepath.Join(customRoot, "shared"),
			filepath.Join(customRoot, "shared", "opencode"),
			filepath.Join(customRoot, "shared", "opencode", ".local"),
			filepath.Join(customRoot, "shared", "opencode", ".local", "share"),
		} {
			info, err := os.Stat(parent)
			if err != nil {
				t.Fatalf("Stat(%q): %v", parent, err)
			}
			if perm := info.Mode().Perm(); perm != 0700 {
				t.Errorf("parent dir %q perm = %04o, want 0700", parent, perm)
			}
		}
		// Leaf mounted dirs get LeafPerm (0777)
		for _, m := range mounts {
			info, err := os.Stat(m.HostPath)
			if err != nil {
				t.Fatalf("Stat(%q): %v", m.HostPath, err)
			}
			if perm := info.Mode().Perm(); perm != 0777 {
				t.Errorf("leaf dir %q perm = %04o, want 0777", m.HostPath, perm)
			}
		}
	})
}

func TestDiffMountsAndDisplay(t *testing.T) {
	claude := Mount{ModName: "claude-code", ContainerPath: "/home/dev/.claude", Isolated: false}
	gemini := Mount{ModName: "gemini-cli", ContainerPath: "/home/dev/.gemini", Isolated: false}
	claudeIso := Mount{ModName: "claude-code", ContainerPath: "/home/dev/.claude", Isolated: true}

	t.Run("DisplayContainerPath and BannerEntries", func(t *testing.T) {
		if got := DisplayContainerPath("/home/dev/.claude"); got != "~/.claude" {
			t.Errorf("DisplayContainerPath = %q, want ~/.claude", got)
		}
		if got := DisplayContainerPath("/other/path"); got != "/other/path" {
			t.Errorf("DisplayContainerPath = %q, want /other/path", got)
		}
		entries := BannerEntries([]Mount{claude, claudeIso})
		if len(entries) != 2 || entries[0] != "~/.claude (shared)" || entries[1] != "~/.claude (isolated)" {
			t.Errorf("BannerEntries = %v", entries)
		}
	})

	t.Run("matching stamped label reports no drift", func(t *testing.T) {
		label := FormatMountLabel([]Mount{claude, gemini})
		d := DiffMounts([]Mount{claude, gemini}, label, true)
		if d.HasDrift() {
			t.Errorf("expected no drift, got %+v", d)
		}
	})

	t.Run("legacy container without label flags desired mounts as added and empty desired as no drift", func(t *testing.T) {
		if d := DiffMounts(nil, "", false); d.HasDrift() {
			t.Errorf("expected no drift when desired is empty, got %+v", d)
		}
		d := DiffMounts([]Mount{claude}, "", false)
		if !d.HasDrift() || d.FormatSummary() != "added: ~/.claude" {
			t.Errorf("legacy diff = %q (%+v), want 'added: ~/.claude'", d.FormatSummary(), d)
		}
	})

	t.Run("reports added, removed, and isolation mode changes", func(t *testing.T) {
		stamped := FormatMountLabel([]Mount{claude, gemini})
		opencode := Mount{ModName: "opencode", ContainerPath: "/home/dev/.config/opencode", Isolated: true}
		d := DiffMounts([]Mount{claudeIso, opencode}, stamped, true)
		if !d.HasDrift() {
			t.Fatal("expected drift")
		}
		want := "added: ~/.config/opencode; removed: ~/.gemini; changed: ~/.claude (shared -> isolated)"
		if got := d.FormatSummary(); got != want {
			t.Errorf("FormatSummary() = %q, want %q", got, want)
		}
	})
}
