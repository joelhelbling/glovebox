package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
)

// containerDevUID is the UID assigned to the non-root `dev` user in all Glovebox OS mods
// (ubuntu, fedora, alpine).
const containerDevUID = 1000

// stateLeafPerm returns the directory permissions to apply to the mounted leaf state
// directory. State root (~/.glovebox/state) and all intermediate parent directories are
// always created 0700 (owner-only on the host), so no other host user can traverse into
// the state tree. On Linux Docker when the host user's UID matches the container `dev`
// UID (1000), the leaf directory stays 0700. On Apple Containers (VirtioFS exposes files
// as root/host UID inside the VM with no uidmap yet; apple/container#165) or hosts where
// UID != 1000, the leaf directory uses 0777 so the non-root `dev` user inside the
// container can create, write, and rename credential files.
func stateLeafPerm() os.FileMode {
	if os.Geteuid() != containerDevUID || (rt != nil && rt.ID() == "apple") {
		return 0777
	}
	return 0700
}

// resolveProjectStateMounts loads effective mods for projectDir (global + project) and
// resolves all mod-declared persist directories into host-to-container state mounts.
// When createDirs is true, missing host directories under ~/.glovebox/state are created.
func resolveProjectStateMounts(projectDir string, createDirs bool) ([]agentstate.Mount, error) {
	var modIDs []string
	seen := make(map[string]bool)

	if globalProfile, err := profile.LoadGlobal(); err == nil && globalProfile != nil {
		for _, id := range globalProfile.Mods {
			if !seen[id] {
				seen[id] = true
				modIDs = append(modIDs, id)
			}
		}
	}
	if projectProfile, err := profile.LoadProject(projectDir); err == nil && projectProfile != nil && !projectProfile.IsGlobal {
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

	mods := make([]*mod.Mod, 0, len(modIDs))
	for _, id := range modIDs {
		m, err := mod.LoadInDir(projectDir, id)
		if err != nil {
			if strings.HasPrefix(err.Error(), "mod not found:") {
				continue
			}
			return nil, err
		}
		mods = append(mods, m)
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
