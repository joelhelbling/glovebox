package cmd

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/joelhelbling/glovebox/internal/envfile"
	"github.com/joelhelbling/glovebox/internal/mod"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/spf13/cobra"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// osDescriptions provides human-friendly descriptions for OS options
var osDescriptions = map[string]string{
	"ubuntu": "Ubuntu 24.04 LTS - Best compatibility, most packages",
	"fedora": "Fedora 41 - Latest packages, good for development",
	"alpine": "Alpine Linux - Minimal, fast, small images",
}

var (
	initBase   bool
	initPreset string
	initOS     string
	initMods   []string
	initYes    bool
)

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Initialize a new glovebox profile",
	Long: `Initialize a new glovebox profile interactively or via flags/presets.

Use --base to create the base image profile (~/.glovebox/profile.yaml).
This defines your standard development environment with your preferred
shell, editor, and tools. Build it once with 'glovebox build --base'.

Without --base, creates a project-specific profile (.glovebox/profile.yaml)
that extends the base image with additional tools for that project.

NON-INTERACTIVE & PRESETS:

  glovebox init --base --preset minimal            # Ubuntu + bash + vim
  glovebox init --base --preset standard           # Ubuntu + zsh + neovim + mise
  glovebox init --base --preset ai --os alpine     # Alpine + zsh + neovim + mise + claude-code
  glovebox init --base --mods zsh,neovim,tmux -y   # Explicit mod list, overwrite without prompt
  glovebox init --mods languages/python,tmux       # Project profile with specific mods

CUSTOMIZATION:

After init, you can customize your environment in several ways:

  • Edit profile.yaml directly to add/remove mods or change settings
  • Create custom mods with 'glovebox mod create <name>'
  • Override built-in mods by copying them to .glovebox/mods/
  • Use 'glovebox mod cat <mod>' to view any mod's configuration

Custom mods can be project-local (.glovebox/mods/) or global (~/.glovebox/mods/).
See 'glovebox mod --help' for more details.`,
	RunE: runInit,
}

func init() {
	initCmd.Flags().BoolVarP(&initBase, "base", "b", false, "Create base profile instead of project-local")
	initCmd.Flags().BoolVar(&initBase, "global", false, "Alias for --base")
	_ = initCmd.Flags().MarkHidden("global")
	initCmd.Flags().StringVar(&initPreset, "preset", "", "Use a curated mod preset (minimal, standard, ai)")
	initCmd.Flags().StringVar(&initOS, "os", "", "Base operating system (ubuntu, fedora, alpine; only valid with --base)")
	initCmd.Flags().StringSliceVar(&initMods, "mods", nil, "Mods to include (comma-separated or repeatable; skips interactive mod prompts)")
	initCmd.Flags().BoolVarP(&initYes, "yes", "y", false, "Non-interactive mode: accept defaults, overwrite existing profile, and skip post-init menu")
	rootCmd.AddCommand(initCmd)
}

func runInit(cmd *cobra.Command, args []string) error {
	return runInitWithReader(cmd, bufio.NewReader(promptReader), false)
}

// runInteractiveBaseInit runs the interactive base profile init flow using an existing reader
// (so callers like 'glovebox run' can share a buffered reader across prompts without losing input).
// It skips the post-init menu and next-steps message so the caller controls image building.
func runInteractiveBaseInit(reader *bufio.Reader) error {
	origBase := initBase
	origPreset := initPreset
	origOS := initOS
	origMods := initMods
	origYes := initYes
	defer func() {
		initBase = origBase
		initPreset = origPreset
		initOS = origOS
		initMods = origMods
		initYes = origYes
	}()

	initBase = true
	initPreset = ""
	initOS = ""
	initMods = nil
	initYes = false

	return runInitWithReader(nil, reader, true)
}

func runInitWithReader(cmd *cobra.Command, reader *bufio.Reader, skipPostInit bool) error {
	// Validate --os flag
	if initOS != "" {
		if !initBase {
			return fmt.Errorf("--os can only be used with --base (project profiles inherit OS from base)")
		}
		if !isOSName(initOS) {
			return fmt.Errorf("invalid OS %q (available: %s)", initOS, strings.Join(mod.KnownOSNames, ", "))
		}
	}

	nonInteractiveMods := initPreset != "" || len(initMods) > 0 || initYes

	// Resolve flag-driven mod selection up front so validation errors fail before prompting
	var selectedMods []string
	var skippedBaseMods []string
	if nonInteractiveMods {
		var err error
		selectedMods, skippedBaseMods, err = selectNonInteractiveMods()
		if err != nil {
			return err
		}
	}

	// Determine profile path
	var profilePath string
	var projectDir string
	if initBase {
		var err error
		profilePath, err = profile.GlobalPath()
		if err != nil {
			return fmt.Errorf("getting global profile path: %w", err)
		}
	} else {
		var err error
		projectDir, err = os.Getwd()
		if err != nil {
			return fmt.Errorf("getting current directory: %w", err)
		}
		profilePath = profile.ProjectPath(projectDir)
	}

	// Check if profile already exists
	if existingProfile, err := profile.Load(profilePath); err == nil && existingProfile != nil && !initYes {
		if existingProfile.WasManuallyEdited() {
			// Profile was manually edited - stronger warning
			colorYellow.Println("⚠ Warning: This profile has been manually edited!")
			fmt.Printf("Profile at %s contains changes made outside of glovebox init.\n", profilePath)
			fmt.Println("Overwriting will lose those customizations.")
			fmt.Print("\nOverwrite anyway? [y/N]: ")
		} else {
			fmt.Printf("Profile already exists at %s\n", profilePath)
			fmt.Print("Overwrite? [y/N]: ")
		}

		response, readErr := reader.ReadString('\n')
		response = strings.TrimSpace(strings.ToLower(response))
		if (readErr != nil && response == "") || (response != "y" && response != "yes") {
			fmt.Println("Aborted.")
			if cmd != nil {
				cmd.SilenceUsage = true
			}
			return ErrAborted
		}
	}

	// Interactive mod selection when not flag-driven
	if !nonInteractiveMods {
		var err error
		selectedMods, err = interactiveModSelection(reader, initBase)
		if err != nil {
			return fmt.Errorf("selecting mods: %w", err)
		}
	}

	if len(selectedMods) == 0 {
		fmt.Println("No mods selected. Aborted.")
		return nil
	}

	// Create and save profile
	p := profile.NewProfile()
	p.Mods = selectedMods

	// Handle suggested_env passthrough variables
	suggestedVars := collectSuggestedEnv(selectedMods, initBase)
	if len(suggestedVars) > 0 && !nonInteractiveMods {
		if passthrough := promptSuggestedEnv(reader, suggestedVars); len(passthrough) > 0 {
			p.PassthroughEnv = passthrough
		}
	}

	p.UpdateContentHash() // Store hash to detect future manual edits

	if err := p.SaveTo(profilePath); err != nil {
		return fmt.Errorf("saving profile: %w", err)
	}

	colorGreen.Printf("✓ Profile created at %s\n", profilePath)

	if !initBase {
		added, err := envfile.EnsureGitignore(projectDir)
		if err != nil {
			colorYellow.Printf("Warning: could not update .gitignore (%v). Add .glovebox/env to .gitignore manually.\n", err)
		} else if added {
			colorGreen.Println("✓ Added .glovebox/env to .gitignore")
		}
	}

	if len(skippedBaseMods) > 0 {
		fmt.Printf("Note: skipped preset mods already in base profile: %s\n", strings.Join(skippedBaseMods, ", "))
	}

	if len(suggestedVars) > 0 && nonInteractiveMods {
		if initBase {
			colorYellow.Printf("Hint: selected mods use %s. Put keys in ~/.glovebox/env (chmod 600), or add to 'passthrough_env' in %s.\n", strings.Join(suggestedVars, ", "), collapsePath(profilePath))
		} else {
			colorYellow.Printf("Hint: selected mods use %s. Put keys in ~/.glovebox/env or .glovebox/env (chmod 600, keep .glovebox/env in .gitignore), or add to 'passthrough_env' in %s.\n", strings.Join(suggestedVars, ", "), collapsePath(profilePath))
		}
	}

	// Offer post-init options (skip entirely during 'glovebox run' handoff, or skip interactive menu in flag-driven mode)
	if !skipPostInit {
		if nonInteractiveMods {
			showNextSteps(initBase)
		} else {
			offerPostInitOptions(reader, profilePath, initBase)
		}
	}

	return nil
}

// loadBaseModSet returns a lookup set of mod IDs (and their OS-stripped base IDs)
// already present in the global base profile.
func loadBaseModSet() map[string]bool {
	globalProfile, err := profile.LoadGlobal()
	if err != nil || globalProfile == nil {
		return nil
	}
	baseModSet := make(map[string]bool, len(globalProfile.Mods)*2)
	for _, id := range globalProfile.Mods {
		baseModSet[id] = true
		baseModSet[stripOSSuffix(id)] = true
	}
	return baseModSet
}

// resolvePresetMods returns the resolved mod IDs for a curated preset name.
func resolvePresetMods(preset, selectedOS string, isBase bool) ([]string, error) {
	var presetMods []string
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "minimal":
		presetMods = []string{"shells/bash", "editors/vim"}
	case "standard":
		presetMods = []string{"shells/zsh", "editors/neovim", "tools/mise"}
	case "ai":
		presetMods = []string{"shells/zsh", "editors/neovim", "tools/mise", "ai/claude-code"}
	default:
		return nil, fmt.Errorf("unknown preset %q (available: minimal, standard, ai)", preset)
	}

	var result []string
	if isBase {
		result = append(result, "os/"+selectedOS)
	}
	for _, m := range presetMods {
		resolvedID, resolvedMod, err := resolveModID(m, selectedOS)
		if err != nil {
			return nil, err
		}
		if err := checkModOSCompatibility(resolvedMod, selectedOS); err != nil {
			return nil, err
		}
		result = append(result, resolvedID)
	}
	return result, nil
}

// selectNonInteractiveMods resolves selected mods from --preset, --os, --mods, and --yes flags.
// For project profiles (!initBase), preset mods already present in the global base profile are
// filtered out and returned in skippedBaseMods so the caller can inform the user.
func selectNonInteractiveMods() ([]string, []string, error) {
	var selectedOS string
	if initBase {
		selectedOS = initOS
		if selectedOS == "" {
			for _, raw := range initMods {
				trimmed := strings.TrimSpace(raw)
				if trimmed == "" {
					continue
				}
				if strings.HasPrefix(trimmed, "os/") || isOSName(trimmed) {
					if _, m, err := resolveModID(trimmed, ""); err == nil && m.Category == "os" {
						selectedOS = m.Name
						break
					}
				}
			}
		}
		if selectedOS == "" {
			selectedOS = "ubuntu"
		}
	} else {
		var err error
		selectedOS, err = getBaseOS()
		if err != nil {
			return nil, nil, err
		}
	}

	var selectedMods []string
	var skippedBaseMods []string
	if initPreset != "" {
		presetMods, err := resolvePresetMods(initPreset, selectedOS, initBase)
		if err != nil {
			return nil, nil, err
		}
		if !initBase {
			baseModSet := loadBaseModSet()
			for _, id := range presetMods {
				if baseModSet[id] || baseModSet[stripOSSuffix(id)] {
					skippedBaseMods = append(skippedBaseMods, id)
					continue
				}
				selectedMods = append(selectedMods, id)
			}
		} else {
			selectedMods = presetMods
		}
	} else if len(initMods) == 0 && initYes {
		if initBase {
			var err error
			selectedMods, err = resolvePresetMods("standard", selectedOS, true)
			if err != nil {
				return nil, nil, err
			}
		} else {
			return nil, nil, fmt.Errorf("--yes on a project profile requires --preset or --mods")
		}
	} else if initBase {
		selectedMods = []string{"os/" + selectedOS}
	}

	seen := make(map[string]bool, len(selectedMods))
	for _, id := range selectedMods {
		seen[id] = true
	}

	for _, rawMod := range initMods {
		rawMod = strings.TrimSpace(rawMod)
		if rawMod == "" {
			continue
		}

		resolvedID, m, err := resolveModID(rawMod, selectedOS)
		if err != nil {
			return nil, nil, err
		}
		if err := checkModOSCompatibility(m, selectedOS); err != nil {
			return nil, nil, err
		}

		if m.Category == "os" {
			if !initBase {
				return nil, nil, fmt.Errorf("project profiles cannot include OS mod %q (OS is inherited from base)", resolvedID)
			}
			oldOSMod := "os/" + selectedOS
			if len(selectedMods) > 0 && selectedMods[0] == oldOSMod {
				delete(seen, oldOSMod)
				selectedMods[0] = resolvedID
				seen[resolvedID] = true
			} else if !seen[resolvedID] {
				selectedMods = append([]string{resolvedID}, selectedMods...)
				seen[resolvedID] = true
			}
			selectedOS = m.Name
			continue
		}

		if !seen[resolvedID] {
			seen[resolvedID] = true
			selectedMods = append(selectedMods, resolvedID)
		}
	}

	if len(selectedMods) == 0 && len(skippedBaseMods) > 0 {
		return nil, nil, fmt.Errorf("all mods in preset %q are already in your base profile (%s); specify --mods to add project-specific mods", initPreset, strings.Join(skippedBaseMods, ", "))
	}

	return selectedMods, skippedBaseMods, nil
}

// collectSuggestedEnv gathers deduplicated suggested_env variables from selectedMods.
// Variables already configured in env files or (for project profiles) in the global profile are excluded.
func collectSuggestedEnv(selectedMods []string, isBase bool) []string {
	existing := make(map[string]bool)
	if !isBase {
		if globalProfile, err := profile.LoadGlobal(); err == nil && globalProfile != nil {
			for _, envVar := range globalProfile.PassthroughEnv {
				existing[envVar] = true
			}
		}
	}
	resolveDir := ""
	if !isBase {
		if cwd, err := os.Getwd(); err == nil {
			resolveDir = cwd
		}
	}
	if res, err := envfile.Resolve(envfile.ResolveOptions{ProjectDir: resolveDir}); err == nil {
		for _, v := range res.FileVars {
			existing[v.Name] = true
		}
	}

	seen := make(map[string]bool)
	var suggested []string
	for _, modID := range selectedMods {
		m, err := mod.Load(modID)
		if err != nil {
			continue
		}
		for _, envVar := range m.SuggestedEnv {
			if existing[envVar] || seen[envVar] {
				continue
			}
			seen[envVar] = true
			suggested = append(suggested, envVar)
		}
	}
	return suggested
}

// promptSuggestedEnv asks the user whether to add suggested environment variables
// to passthrough_env. Defaults to No to preserve sandbox isolation.
func promptSuggestedEnv(reader *bufio.Reader, suggestedVars []string) []string {
	if len(suggestedVars) == 0 {
		return nil
	}
	fmt.Printf("\nSuggested environment variables: %s\n", strings.Join(suggestedVars, ", "))
	fmt.Println("Recommended: put API keys in ~/.glovebox/env or .glovebox/env (chmod 600).")
	fmt.Printf("Pass %s through from host environment instead? [y/N]: ", strings.Join(suggestedVars, ", "))
	response, err := reader.ReadString('\n')
	response = strings.TrimSpace(strings.ToLower(response))
	if err != nil && response == "" {
		return nil
	}
	if response == "y" || response == "yes" {
		return suggestedVars
	}
	return nil
}

// offerPostInitOptions prompts the user with optional next steps after profile creation
func offerPostInitOptions(reader *bufio.Reader, profilePath string, isBase bool) {
	fmt.Println("\nWhat would you like to do next?")
	fmt.Println("  1) Build the image now")
	fmt.Println("  2) Edit the profile in $EDITOR")
	fmt.Println("  3) Create a custom mod")
	fmt.Println("  4) Done (show next steps)")
	fmt.Print("\nSelect option [1]: ")

	input, err := reader.ReadString('\n')
	input = strings.TrimSpace(input)
	if err != nil && input == "" {
		showNextSteps(isBase)
		return
	}

	switch input {
	case "1", "":
		// Build the image
		fmt.Println()
		if isBase {
			runBuildCommand(true)
		} else {
			runBuildCommand(false)
		}
	case "2":
		// Open in editor
		if err := openInEditor(profilePath); err != nil {
			colorYellow.Printf("Could not open editor: %v\n", err)
			fmt.Println("You can manually edit:", profilePath)
		}
	case "3":
		// Create custom mod
		fmt.Print("\nEnter mod name (e.g., 'my-tool' or 'tools/my-tool'): ")
		modName, _ := reader.ReadString('\n')
		modName = strings.TrimSpace(modName)
		if modName != "" {
			createCustomMod(modName, isBase)
		}
	default:
		// Show next steps
		showNextSteps(isBase)
	}
}

// openInEditor opens a file in the user's preferred editor
func openInEditor(filePath string) error {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		// Try common editors
		for _, e := range []string{"vim", "vi", "nano"} {
			if _, err := exec.LookPath(e); err == nil {
				editor = e
				break
			}
		}
	}
	if editor == "" {
		return fmt.Errorf("no editor found (set $EDITOR)")
	}

	cmd := exec.Command(editor, filePath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// createCustomMod runs the mod create command
func createCustomMod(name string, isGlobal bool) {
	args := []string{"mod", "create", name}
	if isGlobal {
		args = append(args, "--global")
	}

	fmt.Printf("\nCreating mod '%s'...\n", name)
	cmd := exec.Command(os.Args[0], args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		colorYellow.Printf("Error creating mod: %v\n", err)
	}
}

// runBuildCommand runs the build command
func runBuildCommand(isBase bool) {
	args := []string{"build"}
	if isBase {
		args = append(args, "--base")
	}

	fmt.Println("Building image...")
	cmd := exec.Command(os.Args[0], args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		colorYellow.Printf("Build failed: %v\n", err)
	}
}

// showNextSteps displays the traditional next steps message
func showNextSteps(isBase bool) {
	fmt.Println("\nNext steps:")
	if isBase {
		fmt.Println("  glovebox build --base   # Build the base image (glovebox:base)")
		fmt.Println("  glovebox run            # Run glovebox in any directory")
	} else {
		fmt.Println("  glovebox build          # Build the project image")
		fmt.Println("  glovebox run            # Run glovebox in this directory")
	}
	fmt.Println("\nCustomization options:")
	fmt.Println("  glovebox mod create <name>   # Create a custom mod")
	fmt.Println("  glovebox mod list            # See available mods")
	fmt.Println("  $EDITOR <profile-path>       # Edit profile directly")
	if isBase {
		fmt.Println("  ~/.glovebox/env              # Shared secrets (KEY=VALUE, chmod 600)")
	} else {
		fmt.Println("  .glovebox/env                # Project secrets (KEY=VALUE, chmod 600, keep in .gitignore)")
	}
}

func interactiveModSelection(reader *bufio.Reader, isBase bool) ([]string, error) {
	var selectedOS string
	var selected []string
	var baseModSet map[string]bool

	if isBase {
		if initOS != "" {
			selectedOS = initOS
		} else {
			// For base profile: prompt for OS selection
			var err error
			selectedOS, err = selectOS(reader)
			if err != nil {
				return nil, err
			}
		}
		// Start with the OS mod
		selected = []string{"os/" + selectedOS}
	} else {
		// For project profile: detect OS from base profile
		var err error
		selectedOS, err = getBaseOS()
		if err != nil {
			return nil, fmt.Errorf("could not determine OS from base profile: %w\nRun 'glovebox init --base' first to create a base profile", err)
		}
		// Load base profile mods so we can annotate mods already included in glovebox:base
		baseModSet = loadBaseModSet()
		// Project profiles don't include the OS mod - they inherit from base
		selected = []string{}
	}

	// Step 2: Select other mods
	modsByCategory, err := mod.ListAll()
	if err != nil {
		return nil, fmt.Errorf("listing mods: %w", err)
	}

	// Sort categories for consistent ordering, with preferred order first
	categoryOrder := []string{"shells", "editors", "tools", "languages", "ai"}
	categoryRank := make(map[string]int)
	for i, cat := range categoryOrder {
		categoryRank[cat] = i
	}

	var categories []string
	for cat := range modsByCategory {
		// Skip os category (already selected) and core category
		if cat == "os" || cat == "core" {
			continue
		}
		categories = append(categories, cat)
	}
	sort.Slice(categories, func(i, j int) bool {
		rankI, knownI := categoryRank[categories[i]]
		rankJ, knownJ := categoryRank[categories[j]]
		if knownI && knownJ {
			return rankI < rankJ
		}
		if knownI {
			return true
		}
		if knownJ {
			return false
		}
		return categories[i] < categories[j]
	})

	fmt.Println("\nSelect additional mods for your glovebox environment.")
	if isBase {
		fmt.Printf("OS: %s (dependencies will be resolved automatically)\n", selectedOS)
	} else {
		fmt.Printf("OS: %s (inherited from base image)\n", selectedOS)
	}

	for _, category := range categories {
		allMods := modsByCategory[category]

		// Filter mods compatible with selected OS
		compatibleMods := filterCompatibleMods(allMods, selectedOS)
		if len(compatibleMods) == 0 {
			continue
		}
		sort.Strings(compatibleMods)

		colorBold.Printf("\n%s:\n", cases.Title(language.English).String(category))

		// Display options
		for i, id := range compatibleMods {
			m, err := mod.Load(id)
			desc := ""
			if err == nil {
				desc = m.Description
			}
			desc = formatInitModDescription(id, desc, baseModSet)
			// Show simplified name (strip OS suffix if present)
			displayName := simplifyModName(id, selectedOS)
			fmt.Printf("  %d) %-20s", i+1, displayName)
			colorDim.Printf(" %s\n", desc)
		}

		// Prompt for selection
		fmt.Printf("Select %s (comma-separated numbers, or 'none'): ", category)
		input, _ := reader.ReadString('\n')
		input = strings.TrimSpace(strings.ToLower(input))

		if input == "" || input == "none" || input == "n" {
			continue
		}

		// Parse selections
		parts := strings.Split(input, ",")
		for _, part := range parts {
			part = strings.TrimSpace(part)
			num, err := strconv.Atoi(part)
			if err != nil || num < 1 || num > len(compatibleMods) {
				fmt.Printf("  Invalid selection: %s (skipped)\n", part)
				continue
			}
			selected = append(selected, compatibleMods[num-1])
		}
	}

	return selected, nil
}

// formatInitModDescription appends "(already in base)" when the mod is already present in baseModSet.
func formatInitModDescription(modID, desc string, baseModSet map[string]bool) string {
	if baseModSet[modID] || baseModSet[stripOSSuffix(modID)] {
		if desc == "" {
			return "(already in base)"
		}
		return desc + " (already in base)"
	}
	return desc
}

// getBaseOS retrieves the OS from the global (base) profile
func getBaseOS() (string, error) {
	globalProfile, err := profile.LoadGlobal()
	if err != nil {
		return "", fmt.Errorf("loading global profile: %w", err)
	}
	if globalProfile == nil {
		return "", fmt.Errorf("no global profile found")
	}

	osName := getProfileOS(globalProfile)
	if osName == "" {
		return "", fmt.Errorf("no OS mod found in global profile")
	}

	return osName, nil
}

// selectOS prompts the user to select an operating system
func selectOS(reader *bufio.Reader) (string, error) {
	fmt.Println("\nSelect your base operating system:")

	// Display OS options with descriptions
	for i, osName := range mod.KnownOSNames {
		desc := osDescriptions[osName]
		fmt.Printf("  %d) %-10s", i+1, osName)
		colorDim.Printf(" %s\n", desc)
	}

	// Default to ubuntu
	fmt.Print("\nSelect OS [1]: ")
	input, _ := reader.ReadString('\n')
	input = strings.TrimSpace(input)

	if input == "" {
		return mod.KnownOSNames[0], nil // Default to ubuntu
	}

	num, err := strconv.Atoi(input)
	if err != nil || num < 1 || num > len(mod.KnownOSNames) {
		return "", fmt.Errorf("invalid OS selection: %s", input)
	}

	return mod.KnownOSNames[num-1], nil
}

// filterCompatibleMods returns only mods that are compatible with the selected OS.
// A mod is compatible if:
// 1. It doesn't require any OS (OS-agnostic)
// 2. It requires the selected OS
// Mods that require a different OS are filtered out.
func filterCompatibleMods(modIDs []string, selectedOS string) []string {
	var compatible []string

	for _, id := range modIDs {
		m, err := mod.Load(id)
		if err != nil {
			continue
		}

		// Check if mod requires a different OS
		requiresDifferentOS := false
		for _, req := range m.Requires {
			if isOSName(req) && req != selectedOS {
				requiresDifferentOS = true
				break
			}
		}

		if !requiresDifferentOS {
			compatible = append(compatible, id)
		}
	}

	return compatible
}

// isOSName checks if a name is a known OS name
func isOSName(name string) bool {
	for _, os := range mod.KnownOSNames {
		if name == os {
			return true
		}
	}
	return false
}

// simplifyModName returns a display-friendly name for a mod.
// For OS-specific mods like "shells/zsh-ubuntu", it strips the category and OS suffix to show "zsh".
// For generic mods like "tools/homebrew", it shows "homebrew".
func simplifyModName(modID string, selectedOS string) string {
	// Extract just the mod name from category/name
	name := modID
	parts := strings.Split(modID, "/")
	if len(parts) > 1 {
		name = parts[1]
	}
	if selectedOS != "" {
		name = strings.TrimSuffix(name, "-"+selectedOS)
	}
	return name
}
