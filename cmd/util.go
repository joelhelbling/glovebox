package cmd

import (
	"os"

	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
)

// collapsePath replaces the user's home directory with ~ for display
func collapsePath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == home {
		return "~"
	}
	if len(path) > len(home) && path[:len(home)+1] == home+"/" {
		return "~" + path[len(home):]
	}
	return path
}

// findOSModName returns the Name of the first mod with Category == "os" in modIDs,
// or an empty string if none is found.
func findOSModName(modIDs []string) string {
	for _, modID := range modIDs {
		m, err := mod.Load(modID)
		if err != nil {
			continue
		}
		if m.Category == "os" {
			return m.Name
		}
	}
	return ""
}

// getProfileOS returns the OS name from the profile's mods. If not found and
// the profile is not the global profile, it falls back to the global profile.
func getProfileOS(p *profile.Profile) string {
	if p == nil {
		return ""
	}
	if osName := findOSModName(p.Mods); osName != "" {
		return osName
	}
	if !p.IsGlobal {
		globalProfile, err := profile.LoadGlobal()
		if err == nil && globalProfile != nil {
			return findOSModName(globalProfile.Mods)
		}
	}
	return ""
}

// getEffectiveOS returns the effective OS name for projectDir by checking
// the project profile first (with fallback to global) and then the global profile.
func getEffectiveOS(projectDir string) string {
	if projectProfile, err := profile.LoadProject(projectDir); err == nil && projectProfile != nil {
		return getProfileOS(projectProfile)
	}
	if globalProfile, err := profile.LoadGlobal(); err == nil && globalProfile != nil {
		return getProfileOS(globalProfile)
	}
	return ""
}

// getEffectiveShell resolves the configured user shell for projectDir by
// collecting global and project mod IDs and delegating to generator.ResolveDefaultShell.
func getEffectiveShell(projectDir string) string {
	var modIDs []string
	if globalProfile, err := profile.LoadGlobal(); err == nil && globalProfile != nil {
		modIDs = append(modIDs, globalProfile.Mods...)
	}
	if projectProfile, err := profile.LoadProject(projectDir); err == nil && projectProfile != nil && !projectProfile.IsGlobal {
		modIDs = append(modIDs, projectProfile.Mods...)
	}

	return generator.ResolveDefaultShell(modIDs)
}
