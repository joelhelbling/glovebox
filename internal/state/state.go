package state

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
)

const containerHomeDir = "/home/dev"

// Mount describes a single persisted state directory bind mount between host and container.
type Mount struct {
	ModName       string // Normalized mod name (e.g., "claude-code")
	PersistSpec   string // Original persist entry from mod (e.g., "~/.claude")
	HostPath      string // Absolute host directory strictly under ~/.glovebox/state/...
	ContainerPath string // Absolute container directory under /home/dev/...
	Isolated      bool   // True when scoped under ~/.glovebox/state/projects/<container>/
}

// ResolveOptions configures state directory resolution and optional directory creation.
type ResolveOptions struct {
	StateRoot     string      // Defaults to StateRoot() (~/.glovebox/state) if empty
	Isolate       bool        // When true, scope state under <StateRoot>/projects/<ContainerName>/
	ContainerName string      // Required when Isolate is true
	CreateDirs    bool        // When true, create missing host directories
	LeafPerm      os.FileMode // Permissions for the mounted leaf directory (defaults to 0700; parent dirs are always 0700)
}

// StateRoot returns the root directory for persisted agent state (~/.glovebox/state).
func StateRoot() (string, error) {
	globalDir, err := profile.GlobalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(globalDir, "state"), nil
}

// ModStateName returns the canonical state directory name for a mod, stripping known OS
// suffixes (-ubuntu, -fedora, -alpine) so switching base OS shares persisted state.
func ModStateName(m *mod.Mod) (string, error) {
	if m == nil {
		return "", fmt.Errorf("mod is nil")
	}
	name := strings.TrimSpace(m.Name)
	for _, suffix := range []string{"-ubuntu", "-fedora", "-alpine"} {
		if strings.HasSuffix(name, suffix) && len(name) > len(suffix) {
			name = strings.TrimSuffix(name, suffix)
			break
		}
	}
	if err := validatePathSegment("mod name", name); err != nil {
		return "", err
	}
	return name, nil
}

func validatePathSegment(kind, seg string) error {
	if seg == "" || seg == "." || seg == ".." {
		return fmt.Errorf("invalid %s %q", kind, seg)
	}
	if strings.ContainsAny(seg, `/\`) || strings.Contains(seg, "..") || strings.ContainsRune(seg, 0) {
		return fmt.Errorf("invalid %s %q", kind, seg)
	}
	return nil
}

// Resolve computes the persisted state mounts for mods.
// Host paths are guaranteed to resolve strictly beneath stateRoot (never to the host's
// own agent directories such as ~/.claude or ~/.codex).
func Resolve(mods []*mod.Mod, opts ResolveOptions) ([]Mount, error) {
	stateRoot := opts.StateRoot
	if stateRoot == "" {
		var err error
		stateRoot, err = StateRoot()
		if err != nil {
			return nil, err
		}
	}
	absRoot, err := filepath.Abs(stateRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving state root: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	if opts.Isolate {
		if err := validatePathSegment("container name", opts.ContainerName); err != nil {
			return nil, fmt.Errorf("isolated state requires a valid container name: %w", err)
		}
	}

	byContainerPath := make(map[string]Mount)
	for _, m := range mods {
		if m == nil || len(m.Persist) == 0 {
			continue
		}
		modName, err := ModStateName(m)
		if err != nil {
			return nil, err
		}

		for _, raw := range m.Persist {
			rel, err := mod.ValidatePersistPath(raw)
			if err != nil {
				return nil, fmt.Errorf("mod %q: %w", m.Name, err)
			}

			containerPath := path.Join(containerHomeDir, rel)
			relOS := filepath.FromSlash(rel)

			var hostPath string
			if opts.Isolate {
				hostPath = filepath.Join(absRoot, "projects", opts.ContainerName, modName, relOS)
			} else {
				hostPath = filepath.Join(absRoot, modName, relOS)
			}
			hostPath = filepath.Clean(hostPath)

			// Hard containment guarantee: hostPath must stay strictly beneath absRoot.
			relCheck, err := filepath.Rel(absRoot, hostPath)
			if err != nil || relCheck == "." || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
				return nil, fmt.Errorf("state path %q escapes state root %q", hostPath, absRoot)
			}

			mount := Mount{
				ModName:       modName,
				PersistSpec:   raw,
				HostPath:      hostPath,
				ContainerPath: containerPath,
				Isolated:      opts.Isolate,
			}

			if prev, exists := byContainerPath[containerPath]; exists {
				if prev.ModName != mount.ModName {
					return nil, fmt.Errorf("conflicting persist path %q declared by both %q and %q", containerPath, prev.ModName, mount.ModName)
				}
				continue
			}
			byContainerPath[containerPath] = mount
		}
	}

	mounts := make([]Mount, 0, len(byContainerPath))
	for _, mt := range byContainerPath {
		mounts = append(mounts, mt)
	}
	sort.Slice(mounts, func(i, j int) bool {
		return mounts[i].ContainerPath < mounts[j].ContainerPath
	})

	if opts.CreateDirs && len(mounts) > 0 {
		if err := EnsureDirsWithMode(absRoot, mounts, opts.LeafPerm); err != nil {
			return nil, err
		}
	}

	return mounts, nil
}

// EnsureDirs creates stateRoot and each mount's host directory (plus intermediate
// subdirectories under stateRoot) with owner-only (0700) permissions.
func EnsureDirs(stateRoot string, mounts []Mount) error {
	return EnsureDirsWithMode(stateRoot, mounts, 0700)
}

// EnsureDirsWithMode creates stateRoot and all intermediate subdirectories under stateRoot
// with owner-only (0700) permissions, and sets leafPerm (defaulting to 0700) on each
// mounted leaf directory. Keeping stateRoot and intermediate parents at 0700 ensures no
// other local host user can traverse into the state tree even when a non-0700 leaf mode
// is required for container UID mapping (e.g., Apple Containers VirtioFS or non-1000 host UID).
func EnsureDirsWithMode(stateRoot string, mounts []Mount, leafPerm os.FileMode) error {
	if len(mounts) == 0 {
		return nil
	}
	if leafPerm == 0 {
		leafPerm = 0700
	}
	absRoot, err := filepath.Abs(stateRoot)
	if err != nil {
		return fmt.Errorf("resolving state root: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	if err := mkdirWithMode(absRoot, 0700); err != nil {
		return err
	}

	for _, m := range mounts {
		rel, err := filepath.Rel(absRoot, m.HostPath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("refusing to create state directory %q outside %q", m.HostPath, absRoot)
		}
		// Create each directory component under absRoot with 0700 permissions, applying
		// leafPerm only on the final mounted directory so umask cannot widen parent dirs.
		segs := strings.Split(filepath.ToSlash(rel), "/")
		cur := absRoot
		for i, seg := range segs {
			cur = filepath.Join(cur, seg)
			mode := os.FileMode(0700)
			if i == len(segs)-1 {
				mode = leafPerm
			}
			if err := mkdirWithMode(cur, mode); err != nil {
				return err
			}
		}
	}
	return nil
}

func mkdirWithMode(dir string, mode os.FileMode) error {
	if err := os.MkdirAll(dir, mode); err != nil {
		return fmt.Errorf("creating state directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		return fmt.Errorf("setting permissions on state directory %s: %w", dir, err)
	}
	return nil
}

// DisplayContainerPath formats a container path under /home/dev using ~ for human output
// (e.g., "/home/dev/.claude" -> "~/.claude").
func DisplayContainerPath(containerPath string) string {
	if strings.HasPrefix(containerPath, containerHomeDir+"/") {
		return "~" + strings.TrimPrefix(containerPath, containerHomeDir)
	}
	return containerPath
}

// BannerEntries returns human-readable entries (e.g. "~/.claude (shared)") for the run banner.
func BannerEntries(mounts []Mount) []string {
	if len(mounts) == 0 {
		return nil
	}
	out := make([]string, len(mounts))
	for i, m := range mounts {
		mode := "shared"
		if m.Isolated {
			mode = "isolated"
		}
		out[i] = fmt.Sprintf("%s (%s)", DisplayContainerPath(m.ContainerPath), mode)
	}
	return out
}

// FormatMountLabel formats mounts into a deterministic, comma-separated label value
// recording persisted container paths and isolation mode (for drift detection on existing containers).
func FormatMountLabel(mounts []Mount) string {
	if len(mounts) == 0 {
		return ""
	}
	entries := make([]string, len(mounts))
	for i, m := range mounts {
		mode := "shared"
		if m.Isolated {
			mode = "isolated"
		}
		entries[i] = fmt.Sprintf("%s:%s", mode, m.ContainerPath)
	}
	sort.Strings(entries)
	return strings.Join(entries, ",")
}

// MountDrift captures differences between a project's desired persisted state mounts and
// the mounts recorded on an existing container's glovebox.persist_mounts label.
type MountDrift struct {
	Added   []string // Desired persist paths missing from the container
	Removed []string // Stamped persist paths no longer declared by any mod
	Changed []string // Persist paths whose isolation mode changed (e.g. "~/.claude (shared -> isolated)")
}

// HasDrift reports whether any persisted state mount drift was detected.
func (d MountDrift) HasDrift() bool {
	return len(d.Added) > 0 || len(d.Removed) > 0 || len(d.Changed) > 0
}

// FormatSummary formats mount drift in the same style as env drift (paths/modes only).
func (d MountDrift) FormatSummary() string {
	var parts []string
	if len(d.Added) > 0 {
		parts = append(parts, fmt.Sprintf("added: %s", strings.Join(d.Added, ", ")))
	}
	if len(d.Removed) > 0 {
		parts = append(parts, fmt.Sprintf("removed: %s", strings.Join(d.Removed, ", ")))
	}
	if len(d.Changed) > 0 {
		parts = append(parts, fmt.Sprintf("changed: %s", strings.Join(d.Changed, ", ")))
	}
	return strings.Join(parts, "; ")
}

// DiffMounts compares desired state mounts against the container's stamped label value.
// For legacy containers without the label (hasLabel == false), any desired mount is
// reported as added, while zero desired mounts report no drift.
func DiffMounts(desired []Mount, stampedLabel string, hasLabel bool) MountDrift {
	var d MountDrift

	desiredMap := make(map[string]string, len(desired))
	desiredPaths := make([]string, 0, len(desired))
	for _, m := range desired {
		mode := "shared"
		if m.Isolated {
			mode = "isolated"
		}
		if _, seen := desiredMap[m.ContainerPath]; !seen {
			desiredPaths = append(desiredPaths, m.ContainerPath)
		}
		desiredMap[m.ContainerPath] = mode
	}
	sort.Strings(desiredPaths)

	if !hasLabel {
		for _, p := range desiredPaths {
			d.Added = append(d.Added, DisplayContainerPath(p))
		}
		return d
	}

	stampedMap := make(map[string]string)
	var stampedPaths []string
	for _, raw := range strings.Split(stampedLabel, ",") {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		mode, cPath, ok := strings.Cut(entry, ":")
		if !ok || cPath == "" {
			continue
		}
		if _, seen := stampedMap[cPath]; !seen {
			stampedPaths = append(stampedPaths, cPath)
		}
		stampedMap[cPath] = mode
	}
	sort.Strings(stampedPaths)

	for _, p := range desiredPaths {
		wantMode := desiredMap[p]
		gotMode, ok := stampedMap[p]
		if !ok {
			d.Added = append(d.Added, DisplayContainerPath(p))
		} else if gotMode != wantMode {
			d.Changed = append(d.Changed, fmt.Sprintf("%s (%s -> %s)", DisplayContainerPath(p), gotMode, wantMode))
		}
	}
	for _, p := range stampedPaths {
		if _, stillDesired := desiredMap[p]; !stillDesired {
			d.Removed = append(d.Removed, DisplayContainerPath(p))
		}
	}

	return d
}
