package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/spf13/cobra"
)

var removeBase bool

var removeCmd = &cobra.Command{
	Use:     "remove <mod>...",
	Aliases: []string{"rm"},
	Short:   "Remove one or more mods from your profile",
	Long: `Remove one or more mods from your glovebox profile.

You can specify full mod IDs (e.g., shells/zsh) or bare names (e.g., zsh).
Use --base (-b) to modify the global base profile instead of a project profile.

Examples:
  glovebox remove ai/opencode
  glovebox rm shells/zsh
  glovebox rm vim claude-code
  glovebox rm --base zsh`,
	Args:              cobra.MinimumNArgs(1),
	ValidArgsFunction: completeProfileMods,
	RunE:              runRemove,
}

func init() {
	removeCmd.Flags().BoolVarP(&removeBase, "base", "b", false, "Remove from base (global) profile instead of project profile")
	rootCmd.AddCommand(removeCmd)
}

func runRemove(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting current directory: %w", err)
	}

	var p *profile.Profile
	if removeBase {
		p, err = profile.LoadGlobal()
		if err != nil {
			return err
		}
		if p == nil {
			return fmt.Errorf("no base profile found. Run 'glovebox init --base' first")
		}
	} else {
		p, err = profile.LoadEffective(cwd)
		if err != nil {
			return err
		}
		if p == nil {
			return fmt.Errorf("no profile found. Run 'glovebox init' or 'glovebox init --base' first")
		}
	}

	// First pass: resolve all args before mutating the profile so ambiguity errors fail cleanly
	type removalEntry struct {
		requested string
		resolved  string
	}
	entries := make([]removalEntry, 0, len(args))
	for _, modID := range args {
		resolvedID, err := resolveModIDForRemoval(modID, p)
		if err != nil {
			return err
		}
		entries = append(entries, removalEntry{requested: modID, resolved: resolvedID})
	}

	// Second pass: remove resolved mods
	var removed []string
	var globalProfile *profile.Profile
	globalLoaded := false
	for _, entry := range entries {
		if !p.RemoveMod(entry.resolved) {
			if !p.IsGlobal {
				if !globalLoaded {
					globalProfile, _ = profile.LoadGlobal()
					globalLoaded = true
				}
				if globalProfile != nil {
					if globalResolved, err := resolveModIDForRemoval(entry.requested, globalProfile); err == nil && globalProfile.HasMod(globalResolved) {
						fmt.Printf("Mod '%s' is not in your project profile (it is in your base profile; use 'glovebox remove --base %s' to remove it there).\n", entry.requested, entry.requested)
						continue
					}
				}
			}
			fmt.Printf("Mod '%s' is not in your profile.\n", entry.requested)
			continue
		}
		removed = append(removed, entry.resolved)
	}

	if len(removed) == 0 {
		return nil
	}

	// Save profile
	if err := p.Save(); err != nil {
		return fmt.Errorf("saving profile: %w", err)
	}

	for _, id := range removed {
		colorGreen.Printf("✓ Removed '%s' from profile\n", id)
	}

	if p.IsGlobal {
		fmt.Println("\nRun 'glovebox build --base' to regenerate your base Dockerfile.")
	} else {
		fmt.Println("\nRun 'glovebox build' to regenerate your Dockerfile.")
	}

	return nil
}

// resolveModIDForRemoval finds the actual mod ID in the profile.
// For category-prefixed IDs, it checks exact match then OS-specific variants.
// For bare names (no "/"), it searches installed mods across all categories and
// returns an error if multiple installed mods match.
func resolveModIDForRemoval(modID string, p *profile.Profile) (string, error) {
	profileOS := getProfileOS(p)

	if strings.Contains(modID, "/") {
		// Check if exact match exists in profile
		for _, id := range p.Mods {
			if id == modID {
				return modID, nil
			}
		}

		// Try with OS suffix based on profile's OS
		if profileOS != "" {
			osVariantID := modID + "-" + profileOS
			for _, id := range p.Mods {
				if id == osVariantID {
					return osVariantID, nil
				}
			}
		}

		// Try all known OS variants (in case profile has a different one)
		for _, osName := range mod.KnownOSNames {
			osVariantID := modID + "-" + osName
			for _, id := range p.Mods {
				if id == osVariantID {
					return osVariantID, nil
				}
			}
		}

		// Return original - will result in "not found" message
		return modID, nil
	}

	// Bare name: match against the name part (after "/") of each mod in p.Mods
	var matches []string
	for _, id := range p.Mods {
		name := id
		if idx := strings.IndexByte(id, '/'); idx >= 0 {
			name = id[idx+1:]
		}
		matched := name == modID
		if !matched && profileOS != "" && name == modID+"-"+profileOS {
			matched = true
		}
		if !matched {
			for _, osName := range mod.KnownOSNames {
				if name == modID+"-"+osName {
					matched = true
					break
				}
			}
		}
		if matched {
			matches = append(matches, id)
		}
	}

	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("mod %q is ambiguous; specify category: %s", modID, strings.Join(matches, ", "))
	}

	return modID, nil
}

// completeProfileMods provides dynamic shell completion for mods in the target profile.
func completeProfileMods(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	var p *profile.Profile
	var err error
	if removeBase {
		p, err = profile.LoadGlobal()
	} else {
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		p, err = profile.LoadEffective(cwd)
	}
	if err != nil || p == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	used := make(map[string]bool, len(args))
	for _, arg := range args {
		used[arg] = true
	}

	var candidates []string
	for _, id := range p.Mods {
		if used[id] {
			continue
		}
		candidates = append(candidates, id)
	}
	return candidates, cobra.ShellCompDirectiveNoFileComp
}
