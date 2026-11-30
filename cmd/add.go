package cmd

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/joelhelbling/glovebox/internal/envfile"
	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/spf13/cobra"
)

var addBase bool

var addCmd = &cobra.Command{
	Use:   "add <mod>...",
	Short: "Add one or more mods to your profile",
	Long: `Add one or more mods to your glovebox profile.

You can specify full mod IDs (e.g., editors/vim) or bare names (e.g., vim).
Use --base (-b) to modify the global base profile instead of a project profile.

Run 'glovebox mod list' to see available mods.

To create your own custom mod, run:
  glovebox mod create <name>

Examples:
  glovebox add shells/fish
  glovebox add vim claude-code
  glovebox add --base zsh neovim
  glovebox add custom/my-tool`,
	Args:              cobra.MinimumNArgs(1),
	ValidArgsFunction: completeAddMods,
	RunE:              runAdd,
}

func init() {
	addCmd.Flags().BoolVarP(&addBase, "base", "b", false, "Add to base (global) profile instead of project profile")
	rootCmd.AddCommand(addCmd)
}

func runAdd(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting current directory: %w", err)
	}

	var p *profile.Profile
	if addBase {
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

	// Get the profile's OS
	profileOS := getProfileOS(p)

	// First pass: resolve and validate all requested mods before mutating the profile
	type resolvedEntry struct {
		id  string
		mod *mod.Mod
	}
	resolved := make([]resolvedEntry, 0, len(args))
	for _, modID := range args {
		resolvedModID, requestedMod, err := resolveModID(modID, profileOS)
		if err != nil {
			return err
		}

		// Check if the mod is compatible with the profile's OS
		if err := checkModOSCompatibility(requestedMod, profileOS); err != nil {
			// Suggest the correct variant
			suggestion := suggestModVariant(resolvedModID, p)
			if suggestion != "" {
				return fmt.Errorf("%s\nDid you mean '%s'?", err.Error(), suggestion)
			}
			return err
		}

		resolved = append(resolved, resolvedEntry{id: resolvedModID, mod: requestedMod})
	}

	// Second pass: add mods to profile
	var added []resolvedEntry
	for _, entry := range resolved {
		if !p.AddMod(entry.id) {
			fmt.Printf("Mod '%s' is already in your profile.\n", entry.id)
			continue
		}
		added = append(added, entry)
	}

	if len(added) == 0 {
		return nil
	}

	// Save profile
	if err := p.Save(); err != nil {
		return fmt.Errorf("saving profile: %w", err)
	}

	for _, entry := range added {
		colorGreen.Printf("✓ Added '%s' to profile\n", entry.id)
		if baseID := stripOSSuffix(entry.id); baseID != entry.id && p.HasMod(baseID) {
			colorYellow.Printf("⚠ Profile already contains generic '%s' alongside '%s' (consider 'glovebox remove %s').\n", baseID, entry.id, baseID)
		}
	}

	// Print non-blocking hints for suggested_env variables not already configured
	existingEnv := make(map[string]bool)
	for _, envVar := range p.PassthroughEnv {
		existingEnv[envVar] = true
	}
	if !addBase {
		if effEnv, err := profile.EffectivePassthroughEnv(cwd); err == nil {
			for _, envVar := range effEnv {
				existingEnv[envVar] = true
			}
		}
	}
	resolveDir := ""
	if !addBase {
		resolveDir = cwd
	}
	if res, err := envfile.Resolve(envfile.ResolveOptions{ProjectDir: resolveDir}); err == nil {
		for _, v := range res.FileVars {
			existingEnv[v.Name] = true
		}
	}
	for _, entry := range added {
		if len(entry.mod.SuggestedEnv) == 0 {
			continue
		}
		var missing []string
		for _, envVar := range entry.mod.SuggestedEnv {
			if !existingEnv[envVar] {
				missing = append(missing, envVar)
			}
		}
		if len(missing) > 0 {
			if p.IsGlobal {
				colorYellow.Printf("Hint: %s uses %s. Put keys in ~/.glovebox/env (chmod 600), or add to 'passthrough_env' in %s.\n",
					entry.id, strings.Join(missing, ", "), collapsePath(p.Path))
			} else {
				colorYellow.Printf("Hint: %s uses %s. Put keys in ~/.glovebox/env or .glovebox/env (chmod 600, keep .glovebox/env in .gitignore), or add to 'passthrough_env' in %s.\n",
					entry.id, strings.Join(missing, ", "), collapsePath(p.Path))
			}
		}
	}

	if p.IsGlobal {
		fmt.Println("\nRun 'glovebox build --base' to regenerate your base Dockerfile.")
	} else {
		fmt.Println("\nRun 'glovebox build' to regenerate your Dockerfile.")
	}

	return nil
}

// checkModOSCompatibility verifies that a mod is compatible with the given OS.
// Returns an error if the mod requires a different OS.
func checkModOSCompatibility(m *mod.Mod, profileOS string) error {
	if profileOS == "" {
		return nil // No OS set, allow anything
	}

	for _, req := range m.Requires {
		// Check if requirement is a known OS that differs from profile's OS
		for _, osName := range mod.KnownOSNames {
			if req == osName && req != profileOS {
				return fmt.Errorf("mod '%s' requires '%s', but your profile uses '%s'", m.Name, req, profileOS)
			}
		}
	}
	return nil
}

// resolveModID attempts to resolve a mod ID, handling both bare names (e.g., "vim" -> "editors/vim-ubuntu")
// and category-prefixed base names (e.g., "editors/vim" -> "editors/vim-ubuntu").
// Returns the resolved mod ID, the loaded mod, and an error if resolution fails.
func resolveModID(modID string, profileOS string) (string, *mod.Mod, error) {
	// Handle bare mod names (no category prefix) by searching across categories
	if !strings.Contains(modID, "/") {
		return resolveBareModID(modID, profileOS)
	}

	// If we have a profile OS and modID isn't already qualified with it, prefer the
	// OS-specific variant (e.g., ai/claude-code-alpine over ai/claude-code on Alpine).
	if profileOS != "" && !strings.HasSuffix(modID, "-"+profileOS) {
		osVariantID := modID + "-" + profileOS
		if m, err := mod.Load(osVariantID); err == nil {
			return osVariantID, m, nil
		}
	}

	// Next, try to load the exact mod ID
	if m, err := mod.Load(modID); err == nil {
		return modID, m, nil
	}

	// Check if there are any OS variants available for this base name
	availableOSs := []string{}
	for _, osName := range mod.KnownOSNames {
		candidate := modID + "-" + osName
		if _, err := mod.Load(candidate); err == nil {
			availableOSs = append(availableOSs, osName)
		}
	}

	if len(availableOSs) > 0 {
		if profileOS == "" {
			return "", nil, fmt.Errorf("mod '%s' requires an OS-specific variant.\nAvailable for: %s\nAdd an OS mod to your profile first (e.g., 'glovebox add os/ubuntu')",
				modID, strings.Join(availableOSs, ", "))
		}
		return "", nil, fmt.Errorf("mod '%s' is not available for '%s'.\nAvailable for: %s",
			modID, profileOS, strings.Join(availableOSs, ", "))
	}

	return "", nil, fmt.Errorf("mod '%s' not found. Run 'glovebox mod list' to see available mods", modID)
}

// resolveBareModID searches across all categories in deterministic sorted order
// for a mod name that does not include a category prefix.
func resolveBareModID(modID string, profileOS string) (string, *mod.Mod, error) {
	modsByCategory, err := mod.ListAll()
	if err != nil {
		return "", nil, fmt.Errorf("listing mods: %w", err)
	}

	categories := make([]string, 0, len(modsByCategory))
	for cat := range modsByCategory {
		categories = append(categories, cat)
	}
	sort.Strings(categories)

	var candidates []string
	seen := make(map[string]bool)

	for _, cat := range categories {
		baseID := cat + "/" + modID
		if cat == "core" {
			baseID = modID
		}
		if seen[baseID] {
			continue
		}

		matched := false
		if _, err := mod.Load(baseID); err == nil {
			matched = true
		} else if profileOS != "" {
			if _, err := mod.Load(baseID + "-" + profileOS); err == nil {
				matched = true
			}
		}

		if matched {
			seen[baseID] = true
			candidates = append(candidates, baseID)
		}
	}

	if len(candidates) == 1 {
		// Top-level core mod without "/" can be loaded directly to avoid recursion
		if !strings.Contains(candidates[0], "/") {
			m, err := mod.Load(candidates[0])
			if err == nil {
				return candidates[0], m, nil
			}
		}
		return resolveModID(candidates[0], profileOS)
	}
	if len(candidates) > 1 {
		return "", nil, fmt.Errorf("mod %q is ambiguous; specify category: %s", modID, strings.Join(candidates, ", "))
	}

	// No direct match for profileOS; check if any category has OS variants for other KnownOSNames
	var variantCandidates []string
	seenVariants := make(map[string]bool)
	for _, cat := range categories {
		baseID := cat + "/" + modID
		if cat == "core" {
			baseID = modID
		}
		if seenVariants[baseID] {
			continue
		}
		for _, osName := range mod.KnownOSNames {
			if _, err := mod.Load(baseID + "-" + osName); err == nil {
				seenVariants[baseID] = true
				variantCandidates = append(variantCandidates, baseID)
				break
			}
		}
	}

	if len(variantCandidates) == 1 {
		if strings.Contains(variantCandidates[0], "/") {
			return resolveModID(variantCandidates[0], profileOS)
		}
	}
	if len(variantCandidates) > 1 {
		return "", nil, fmt.Errorf("mod %q is ambiguous; specify category: %s", modID, strings.Join(variantCandidates, ", "))
	}

	return "", nil, fmt.Errorf("mod '%s' not found. Run 'glovebox mod list' to see available mods", modID)
}

// stripOSSuffix removes a trailing "-<os>" suffix from a mod ID if present.
func stripOSSuffix(id string) string {
	for _, osName := range mod.KnownOSNames {
		suffix := "-" + osName
		if strings.HasSuffix(id, suffix) {
			return strings.TrimSuffix(id, suffix)
		}
	}
	return id
}

// completeAddMods provides dynamic shell completion for `glovebox add`,
// excluding mods already present in the target profile as well as already-specified args.
func completeAddMods(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	var installed []string
	var p *profile.Profile
	var err error
	if addBase {
		p, err = profile.LoadGlobal()
	} else if cwd, cwdErr := os.Getwd(); cwdErr == nil {
		p, err = profile.LoadEffective(cwd)
	}
	if err == nil && p != nil {
		installed = p.Mods
	}
	return completeModsExcluding(args, toComplete, installed)
}

// completeAvailableMods provides dynamic shell completion for all available mods,
// consolidating OS-specific variants to their base ID and excluding already-specified args.
func completeAvailableMods(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeModsExcluding(args, toComplete, nil)
}

func completeModsExcluding(args []string, toComplete string, extraExcluded []string) ([]string, cobra.ShellCompDirective) {
	modsByCategory, err := mod.ListAll()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	used := make(map[string]bool, len(args)+len(extraExcluded))
	for _, arg := range args {
		used[arg] = true
		used[stripOSSuffix(arg)] = true
	}
	for _, id := range extraExcluded {
		used[id] = true
		used[stripOSSuffix(id)] = true
	}

	consolidated := make(map[string]bool)
	bareCounts := make(map[string]int)
	bareToFull := make(map[string]string)

	for _, ids := range modsByCategory {
		for _, id := range ids {
			baseID := stripOSSuffix(id)
			if consolidated[baseID] {
				continue
			}
			consolidated[baseID] = true
			if idx := strings.IndexByte(baseID, '/'); idx >= 0 {
				bare := baseID[idx+1:]
				bareCounts[bare]++
				bareToFull[bare] = baseID
			}
		}
	}

	candidates := make([]string, 0, len(consolidated))
	for baseID := range consolidated {
		bare := baseID
		if idx := strings.IndexByte(baseID, '/'); idx >= 0 {
			bare = baseID[idx+1:]
		}
		if used[baseID] || (bareCounts[bare] == 1 && used[bare]) {
			continue
		}
		candidates = append(candidates, baseID)
	}

	// Also offer unambiguous bare names when the user is completing without a category prefix
	if toComplete != "" && !strings.Contains(toComplete, "/") {
		for bare, count := range bareCounts {
			if count != 1 {
				continue
			}
			full := bareToFull[bare]
			if used[bare] || used[full] {
				continue
			}
			candidates = append(candidates, bare)
		}
	}

	sort.Strings(candidates)
	return candidates, cobra.ShellCompDirectiveNoFileComp
}

// suggestModVariant suggests an alternative mod if the user requested one for a different OS.
// For example, if user requests "shells/zsh-fedora" but profile uses ubuntu, suggest "shells/zsh-ubuntu".
func suggestModVariant(modID string, p *profile.Profile) string {
	profileOS := getProfileOS(p)
	if profileOS == "" {
		return ""
	}

	// Try to find a variant for the profile's OS
	// Handle cases like "shells/zsh-fedora" -> "shells/zsh-ubuntu"
	for _, osName := range mod.KnownOSNames {
		if osName == profileOS {
			continue
		}
		suffix := "-" + osName
		if strings.HasSuffix(modID, suffix) {
			// Try replacing with profile's OS
			candidate := strings.TrimSuffix(modID, suffix) + "-" + profileOS
			if _, err := mod.Load(candidate); err == nil {
				return candidate
			}
		}
	}

	// Handle case where user just types "zsh" but needs "shells/zsh-ubuntu"
	// First, check if a category-prefixed version exists
	for _, category := range []string{"shells", "editors", "tools", "languages", "ai"} {
		// Try with OS suffix
		candidate := category + "/" + modID + "-" + profileOS
		if _, err := mod.Load(candidate); err == nil {
			return candidate
		}
		// Try without OS suffix
		candidate = category + "/" + modID
		if _, err := mod.Load(candidate); err == nil {
			return candidate
		}
	}

	return ""
}
