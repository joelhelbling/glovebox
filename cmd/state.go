package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
	"github.com/joelhelbling/glovebox/internal/ui"
)

// containerDevUID is the UID assigned to the non-root `dev` user in all Glovebox OS mods
// (ubuntu, fedora, alpine).
const containerDevUID = 1000

// Overridable in tests.
var (
	hostEUID = os.Geteuid
	hostGOOS = goruntime.GOOS
)

// stateLeafPerm returns the directory permissions to apply to the mounted leaf state
// directory. State root (~/.glovebox/state) and all intermediate parent directories are
// always created 0700 (owner-only on the host), so no other local host user can traverse
// into the state tree.
//
// On Linux Docker when the host user's UID matches the container `dev` UID (1000), the
// mounted leaf directory stays 0700.
//
// On Apple Containers (VZSharedDirectory VirtioFS exposes files as root/host UID inside
// the Linux VM with no uidmap yet; apple/container#165) and on Linux Docker when host
// UID != 1000 (container `dev` is UID 1000 and running the container with --user hostUID
// would break /home/dev, mise, and homebrew ownership in the image), the mounted leaf
// directory uses 0777 so `dev` can create, write, and rename credential files while the
// 0700 parent directories preserve host-level isolation from other local users.
func stateLeafPerm() os.FileMode {
	if hostEUID() != containerDevUID || (rt != nil && rt.ID() == "apple") {
		return 0777
	}
	return 0700
}

// stateUIDMismatchWarning returns a user-facing warning when mounting persisted state on
// Linux Docker with a host UID that differs from container dev UID 1000, or empty string
// when no mismatch exists.
func stateUIDMismatchWarning(mounts []agentstate.Mount) string {
	if len(mounts) == 0 || hostGOOS != "linux" || rt == nil || rt.ID() != "docker" {
		return ""
	}
	uid := hostEUID()
	if uid == containerDevUID {
		return ""
	}
	return fmt.Sprintf(
		"Host UID %d differs from container dev UID %d on Linux Docker. Mounted state leaf directories use 0777 inside a 0700 ~/.glovebox/state parent so dev can write, but files created by the container will be owned by UID %d on the host and may require sudo to read or delete.",
		uid, containerDevUID, containerDevUID,
	)
}

func printStateUIDWarning(mounts []agentstate.Mount) {
	if msg := stateUIDMismatchWarning(mounts); msg != "" {
		prompt := ui.NewPrompt()
		chatterBlock(prompt.RenderWarning(msg))
	}
}

// resolveProjectStateMounts loads effective mods for projectDir (global + project,
// including transitive `requires` dependencies just like `glovebox build`) and resolves
// all mod-declared persist directories into host-to-container state mounts.
// When createDirs is true, missing host directories under ~/.glovebox/state are created
// without following symlinks and verified via EvalSymlinks containment.
func resolveProjectStateMounts(projectDir string, createDirs bool) ([]agentstate.Mount, error) {
	globalProfile, err := profile.LoadGlobal()
	if err != nil {
		return nil, fmt.Errorf("loading global profile: %w", err)
	}
	projectProfile, err := profile.LoadProject(projectDir)
	if err != nil {
		return nil, fmt.Errorf("loading project profile: %w", err)
	}

	var modIDs []string
	seen := make(map[string]bool)
	if globalProfile != nil {
		for _, id := range globalProfile.Mods {
			if !seen[id] {
				seen[id] = true
				modIDs = append(modIDs, id)
			}
		}
	}
	if projectProfile != nil && !projectProfile.IsGlobal {
		for _, id := range projectProfile.Mods {
			if !seen[id] {
				seen[id] = true
				modIDs = append(modIDs, id)
			}
		}
	}

	if len(modIDs) == 0 {
		return nil, nil
	}

	// Resolve transitively (matching generator/build behavior) so persist declarations on
	// required dependency mods are always picked up and missing mods are never silently skipped.
	mods, err := mod.LoadMultipleInDir(projectDir, modIDs)
	if err != nil {
		return nil, err
	}

	isolate, err := profile.EffectiveIsolateState(projectDir)
	if err != nil {
		return nil, fmt.Errorf("checking isolate_state setting: %w", err)
	}

	// Always scope isolated state by the deterministic project container name (even for
	// --rm ephemeral runs) so --rm shares the project's isolated dir without leaking
	// per-PID directories and matches `glovebox status`.
	containerName := docker.ContainerName(projectDir)

	return agentstate.Resolve(mods, agentstate.ResolveOptions{
		Isolate:       isolate,
		ContainerName: containerName,
		CreateDirs:    createDirs,
		LeafPerm:      stateLeafPerm(),
	})
}

// verifyStateMountsBeforeRun performs a final EvalSymlinks containment check immediately
// before building `-v` bind mount arguments.
func verifyStateMountsBeforeRun(mounts []agentstate.Mount) error {
	if len(mounts) == 0 {
		return nil
	}
	stateRoot, err := agentstate.StateRoot()
	if err != nil {
		return err
	}
	for _, m := range mounts {
		if err := agentstate.VerifyMountContainment(stateRoot, m.HostPath); err != nil {
			return err
		}
	}
	return nil
}

// containerPersistMountPaths inspects containerName (best-effort) to extract mounted
// persisted state paths from its glovebox.persist_mounts label for diff noise filtering.
func containerPersistMountPaths(containerName string) []string {
	if rt == nil {
		return nil
	}
	st, err := rt.InspectContainer(containerName)
	if err != nil || st == nil || !st.Exists {
		return nil
	}
	return agentstate.ParseMountPaths(st.Labels[runtime.PersistMountsLabel])
}

// projectIsolatedStateDir returns the per-project isolated state directory
// (~/.glovebox/state/projects/<container-name>) verified strictly beneath state.StateRoot().
func projectIsolatedStateDir(projectDir string) (string, error) {
	stateRoot, err := agentstate.StateRoot()
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(stateRoot)
	if err != nil {
		return "", err
	}
	containerName := docker.ContainerName(projectDir)
	projDir := filepath.Clean(filepath.Join(absRoot, "projects", containerName))
	rel, err := filepath.Rel(absRoot, projDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("refusing to resolve state path outside %s", absRoot)
	}
	return projDir, nil
}
