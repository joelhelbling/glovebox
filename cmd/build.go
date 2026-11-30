package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/joelhelbling/glovebox/internal/digest"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	"github.com/spf13/cobra"
)

var (
	buildForce    bool
	buildGenerate bool
	buildBase     bool
)

var buildCmd = &cobra.Command{
	Use:   "build",
	Short: "Generate Dockerfile and build image",
	Long: `Generate a Dockerfile from your profile mods and build the Docker image.

For the global profile (~/.glovebox/profile.yaml), this builds glovebox:base.
For project profiles (.glovebox/profile.yaml), this builds a project-specific
image that extends glovebox:base.

Use --base to explicitly build only the base image.

If the Dockerfile has been modified since last generation, you'll be prompted
to choose how to proceed.`,
	RunE: runBuild,
}

func init() {
	buildCmd.Flags().BoolVarP(&buildForce, "force", "f", false, "Force regeneration without prompts")
	buildCmd.Flags().BoolVar(&buildGenerate, "generate-only", false, "Only generate Dockerfile, don't build image")
	buildCmd.Flags().BoolVar(&buildBase, "base", false, "Build only the base image (from global profile)")
	rootCmd.AddCommand(buildCmd)
}

func runBuild(cmd *cobra.Command, args []string) error {
	if buildGenerate {
		_ = ensureRuntime()
	} else {
		if err := ensureRuntime(); err != nil {
			return err
		}
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting current directory: %w", err)
	}

	// Determine what to build
	var buildErr error
	if buildBase {
		// Explicitly building base image
		buildErr = buildBaseImage()
	} else {
		// Check for project profile first
		projectProfile, err := profile.LoadProject(cwd)
		if err != nil {
			return fmt.Errorf("checking project profile: %w", err)
		}

		if projectProfile != nil {
			// Project profile exists - build project image (which requires base)
			buildErr = buildProjectImage(projectProfile)
		} else {
			// No project profile - check for global profile and build base
			globalProfile, err := profile.LoadGlobal()
			if err != nil {
				return fmt.Errorf("checking global profile: %w", err)
			}

			if globalProfile != nil {
				buildErr = buildBaseImage()
			} else {
				return fmt.Errorf("no profile found. Run 'glovebox init' or 'glovebox init --base' first")
			}
		}
	}

	if (errors.Is(buildErr, ErrAborted) || errors.Is(buildErr, errStdinOwnedByCommand)) && cmd != nil {
		cmd.SilenceUsage = true
	}
	return buildErr
}

func buildBaseImage() error {
	globalProfile, err := profile.LoadGlobal()
	if err != nil {
		return fmt.Errorf("loading global profile: %w", err)
	}
	if globalProfile == nil {
		return fmt.Errorf("no global profile found. Run 'glovebox init --base' first")
	}

	dockerfilePath := globalProfile.DockerfilePath()
	imageName := "glovebox:base"

	// Generate new Dockerfile content
	newContent, err := generator.GenerateBase(globalProfile.Mods)
	if err != nil {
		return fmt.Errorf("generating Dockerfile: %w", err)
	}

	return buildImage(globalProfile, dockerfilePath, imageName, newContent, "")
}

func buildProjectImage(p *profile.Profile) error {
	// Check base image and get its digest (auto-building base when building, not generating)
	var baseDigest string
	if rt != nil {
		var err error
		baseDigest, err = rt.GetImageDigest("glovebox:base")
		if errors.Is(err, runtime.ErrImageNotFound) {
			if !buildGenerate {
				chatterPlainf("Base image not found. Building glovebox:base first...\n")
				if err := buildBaseImage(); err != nil {
					return fmt.Errorf("building base image: %w", err)
				}
				chatterPlainf("\n")
				baseDigest, err = rt.GetImageDigest("glovebox:base")
				if err != nil {
					return fmt.Errorf("getting base image digest: %w", err)
				}
			}
		} else if err != nil && !buildGenerate {
			return fmt.Errorf("getting base image digest: %w", err)
		}

		if baseDigest != "" {
			recordedBase := p.GetBaseDigest(rt.ID())
			if recordedBase != "" && recordedBase != baseDigest {
				chatterf("⚠ Base image has changed since last build\n")
				chatterPlainf("Project image will be rebuilt with new base.\n")
				chatterPlainf("\n")
			}
		}
	} else if !buildGenerate {
		return fmt.Errorf("base image glovebox:base not found. Run 'glovebox build --base' first")
	}

	dockerfilePath := p.DockerfilePath()
	imageName := p.ImageName()

	// Load global profile to get base mods for filtering
	globalProfile, err := profile.LoadGlobal()
	if err != nil {
		return fmt.Errorf("loading global profile: %w", err)
	}
	var baseMods []string
	if globalProfile != nil {
		baseMods = globalProfile.Mods
	}

	// Generate new Dockerfile content, excluding mods already in base
	newContent, err := generator.GenerateProject(p.Mods, baseMods)
	if err != nil {
		return fmt.Errorf("generating Dockerfile: %w", err)
	}

	return buildImage(p, dockerfilePath, imageName, newContent, baseDigest)
}

func buildImage(p *profile.Profile, dockerfilePath, imageName, newContent, baseDigest string) error {
	// Check commit-overwrite protection before modifying the Dockerfile or profile.
	if !buildGenerate && !buildForce && rt != nil {
		recordedDigest := p.GetImageDigest(rt.ID())
		if recordedDigest != "" {
			currentDigest, err := rt.GetImageDigest(imageName)
			if err != nil && !errors.Is(err, runtime.ErrImageNotFound) {
				chatterf("Warning: could not inspect current image digest: %v\n", err)
			} else if err == nil && currentDigest != "" && currentDigest != recordedDigest {
				if rt.Capabilities().SupportsCommit {
					chatterf("⚠ Image %s has been modified since the last 'glovebox build' (e.g., via 'glovebox commit').\n", imageName)
					chatterf("  Rebuilding from the Dockerfile will overwrite those committed changes.\n")
					chatterPlainf("\nTo preserve your changes permanently across rebuilds:\n")
					printCustomModGuidance()
					chatterPlainf("\n")
				} else {
					chatterf("⚠ Image %s has changed since the last 'glovebox build'.\n", imageName)
					chatterf("  Rebuilding from the Dockerfile will replace the current image.\n")
					chatterPlainf("\n")
				}

				if promptBlockedByCommand() {
					return fmt.Errorf("glovebox needs to confirm how to rebuild %s; run 'glovebox build' first: %w", imageName, errStdinOwnedByCommand)
				}

				chatterPlainf("Proceed with rebuild? [y/N]: ")
				if !confirmPrompt() {
					chatterPlainf("Aborted.\n")
					return ErrAborted
				}
			}
		}
	}

	newDigest := digest.Calculate(newContent)
	effectiveDigest := newDigest
	needWrite := true

	// Check if Dockerfile exists and has been modified
	existingContent, err := os.ReadFile(dockerfilePath)
	dockerfileExists := err == nil

	if dockerfileExists && !buildForce {
		existingDigest := digest.Calculate(string(existingContent))

		// Case 1: Dockerfile matches what we'd generate - no changes needed
		if existingDigest == newDigest {
			needWrite = false
			chatterGreenf("✓ Dockerfile is already up to date (%s)\n", dockerfilePath)
		} else if p.Build.DockerfileDigest != "" && existingDigest == p.Build.DockerfileDigest {
			// Case 2: Dockerfile was generated by us but profile changed
			chatterPlainf("Profile has changed since last build.\n")
			chatterPlainf("Regenerating Dockerfile...\n")
		} else if p.Build.DockerfileDigest != "" {
			// Case 3: Dockerfile was modified externally
			chatterf("⚠ Dockerfile has been modified since last generation\n")
			chatterf("  Path: %s\n\n", dockerfilePath)

			// Show diff
			if err := showDiff(string(existingContent), newContent); err != nil {
				chatterPlainf("(Could not show diff: %v)\n", err)
			}

			// Show instructions for preserving changes
			chatterPlainf("\nTo preserve your manual changes:\n")
			printCustomModGuidance()
			chatterPlainf("\n")

			// Prompt for action
			action, err := promptBuildAction()
			if err != nil {
				if errors.Is(err, ErrAborted) {
					chatterPlainf("Aborted.\n")
				}
				return err
			}

			switch action {
			case "keep":
				needWrite = false
				effectiveDigest = existingDigest
				chatterGreenf("✓ Keeping current Dockerfile and updating digest\n")
			case "regenerate":
				// Fall through to regenerate
			}
		}
	}

	if needWrite {
		// Ensure directory exists
		dockerfileDir := filepath.Dir(dockerfilePath)
		if err := os.MkdirAll(dockerfileDir, 0755); err != nil {
			return fmt.Errorf("creating directory: %w", err)
		}

		// Write new Dockerfile
		if err := os.WriteFile(dockerfilePath, []byte(newContent), 0644); err != nil {
			return fmt.Errorf("writing Dockerfile: %w", err)
		}

		chatterGreenf("✓ Generated Dockerfile (%s)\n", dockerfilePath)
	}

	if buildGenerate {
		// Save Dockerfile metadata only; do not alter built Dockerfile, image, or base digests.
		if needWrite || p.Build.DockerfileDigest != effectiveDigest || p.Build.ImageName != imageName {
			p.UpdateBuildInfo(effectiveDigest)
			p.Build.ImageName = imageName
			if err := p.Save(); err != nil {
				return fmt.Errorf("saving profile: %w", err)
			}
		}
		return nil
	}

	if err := runImageBuild(dockerfilePath, imageName); err != nil {
		return err
	}

	// Record build metadata only after the image build succeeds.
	builtDigest, err := rt.GetImageDigest(imageName)
	if err != nil {
		chatterf("Warning: could not record image digest: %v\n", err)
	}

	p.UpdateBuildInfo(effectiveDigest)
	p.Build.ImageName = imageName
	p.SetBuiltDockerfileDigest(rt.ID(), effectiveDigest)
	if builtDigest != "" {
		p.SetImageDigest(rt.ID(), builtDigest)
	}
	if baseDigest != "" {
		p.SetBaseDigest(rt.ID(), baseDigest)
	}
	if err := p.Save(); err != nil {
		return fmt.Errorf("saving profile: %w", err)
	}

	return nil
}

func printCustomModGuidance() {
	chatterPlainf("  1. Run: glovebox mod create <name>      (creates custom/<name>.yaml)\n")
	chatterPlainf("  2. Put your changes in run_as_root / run_as_user / env\n")
	chatterPlainf("  3. Run: glovebox add custom/<name>\n")
	chatterPlainf("  4. Run: glovebox build\n")
}

func promptBuildAction() (string, error) {
	if promptBlockedByCommand() {
		return "", fmt.Errorf("glovebox needs to confirm how to rebuild this image; run 'glovebox build' first: %w", errStdinOwnedByCommand)
	}

	reader := bufio.NewReader(promptReader)
	chatterPlainf("Proceed? [r]egenerate / [k]eep changes / [a]bort: ")
	input, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}

	input = strings.TrimSpace(strings.ToLower(input))
	switch input {
	case "r", "regenerate":
		return "regenerate", nil
	case "k", "keep":
		return "keep", nil
	default:
		return "", ErrAborted
	}
}

func showDiff(existing, new string) error {
	// Create temp files for diff
	existingFile, err := os.CreateTemp("", "dockerfile-existing-*")
	if err != nil {
		return err
	}
	defer os.Remove(existingFile.Name())

	newFile, err := os.CreateTemp("", "dockerfile-new-*")
	if err != nil {
		return err
	}
	defer os.Remove(newFile.Name())

	if _, err := existingFile.WriteString(existing); err != nil {
		return err
	}
	existingFile.Close()

	if _, err := newFile.WriteString(new); err != nil {
		return err
	}
	newFile.Close()

	// Run diff
	cmd := exec.Command("diff", "-u", "--color=always",
		"--label", "Current Dockerfile",
		"--label", "Generated Dockerfile",
		existingFile.Name(), newFile.Name())
	cmd.Stdout = chatterWriter()
	cmd.Stderr = os.Stderr

	// diff returns exit code 1 when files differ, which is expected
	cmd.Run()

	return nil
}

func runImageBuild(dockerfilePath, imageName string) error {
	chatterPlainf("\nBuilding image %s...\n", imageName)

	dockerfileDir := filepath.Dir(dockerfilePath)

	if err := rt.BuildImage(dockerfilePath, dockerfileDir, imageName); err != nil {
		return fmt.Errorf("image build failed: %w", err)
	}

	chatterGreenf("\n✓ Image %s built successfully\n", imageName)
	return nil
}
