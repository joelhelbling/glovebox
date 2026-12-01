package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joelhelbling/glovebox/internal/docker"
	"github.com/joelhelbling/glovebox/internal/envfile"
	"github.com/joelhelbling/glovebox/internal/generator"
	"github.com/joelhelbling/glovebox/internal/profile"
	"github.com/joelhelbling/glovebox/internal/runtime"
	agentstate "github.com/joelhelbling/glovebox/internal/state"
	"github.com/joelhelbling/glovebox/internal/ui"
	"github.com/spf13/cobra"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show profile and Dockerfile status",
	Long:  `Show the current status of your glovebox profiles, images, and Dockerfiles.`,
	RunE:  runStatus,
}

func init() {
	rootCmd.AddCommand(statusCmd)
}

func runStatus(cmd *cobra.Command, args []string) error {
	rtErr := ensureRuntime()
	if rtErr != nil && errors.Is(rtErr, runtime.ErrUnknownRuntime) {
		return rtErr
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting current directory: %w", err)
	}

	// Check global profile
	globalProfile, err := profile.LoadGlobal()
	if err != nil {
		return fmt.Errorf("checking global profile: %w", err)
	}

	// Check project profile
	projectProfile, err := profile.LoadProject(cwd)
	if err != nil {
		return fmt.Errorf("checking project profile: %w", err)
	}

	// Build sections
	var sections []ui.StatusSection

	// Base image section
	sections = append(sections, buildBaseSection(globalProfile))

	// Project image section
	sections = append(sections, buildProjectSection(projectProfile, globalProfile))

	// Container section
	sections = append(sections, buildContainerSection(cwd, rtErr))

	// Render
	status := ui.NewStatus()
	status.Print(sections)
	fmt.Print(status.RenderLogo())
	fmt.Println()

	return nil
}

func buildBaseSection(globalProfile *profile.Profile) ui.StatusSection {
	section := ui.StatusSection{Title: "Base Image"}

	if globalProfile == nil {
		section.Items = append(section.Items,
			ui.StatusItem{Label: "Profile", Value: "Not configured", Status: ui.StatusWarning},
			ui.StatusItem{Value: "Run 'glovebox init --base' to create.", Status: ui.StatusInfo},
		)
		return section
	}

	// Image status
	imageStatus := ui.StatusOK
	imageNote := ""
	if rt == nil {
		imageStatus = ui.StatusWarning
		imageNote = "Not checked (runtime unavailable)"
	} else {
		currentDigest, err := rt.GetImageDigest("glovebox:base")
		if errors.Is(err, runtime.ErrImageNotFound) {
			imageStatus = ui.StatusWarning
			imageNote = "Run 'glovebox build --base' to build."
		} else if err != nil {
			imageStatus = ui.StatusWarning
			imageNote = firstLine(err.Error())
		} else if rt.Capabilities().SupportsCommit {
			if recorded := globalProfile.GetImageDigest(rt.ID()); recorded != "" && currentDigest != "" && currentDigest != recorded {
				imageStatus = ui.StatusWarning
				imageNote = "Image has committed changes not in Dockerfile (rebuilding will overwrite them)"
			}
		}
	}
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Image", Value: "glovebox:base", Status: imageStatus, Note: imageNote},
	)

	// Profile path
	globalPath, _ := profile.GlobalPath()
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Profile", Value: collapsePath(globalPath)},
	)

	// Mods
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Mods", Value: fmt.Sprintf("%d", len(globalProfile.Mods))},
	)
	for _, m := range globalProfile.Mods {
		section.Items = append(section.Items,
			ui.StatusItem{Value: m, IsList: true, Indent: 1},
		)
	}

	// Dockerfile status
	dockerfilePath := globalProfile.DockerfilePath()
	section.Items = append(section.Items, getDockerfileStatusItems(globalProfile, dockerfilePath, func(mods []string) (string, error) {
		return generator.GenerateBase(mods)
	})...)

	return section
}

func buildProjectSection(projectProfile *profile.Profile, globalProfile *profile.Profile) ui.StatusSection {
	section := ui.StatusSection{Title: "Project Image"}

	if projectProfile == nil {
		section.Items = append(section.Items,
			ui.StatusItem{Label: "Profile", Value: "None (will use glovebox:base)", Status: ui.StatusInfo},
			ui.StatusItem{Value: "Run 'glovebox init' to create a project-specific profile.", Status: ui.StatusInfo},
		)
		return section
	}

	// Image status
	imageName := projectProfile.ImageName()
	imageStatus := ui.StatusOK
	imageNote := ""
	if rt == nil {
		imageStatus = ui.StatusWarning
		imageNote = "Not checked (runtime unavailable)"
	} else {
		currentDigest, err := rt.GetImageDigest(imageName)
		if errors.Is(err, runtime.ErrImageNotFound) {
			imageStatus = ui.StatusWarning
			imageNote = "Run 'glovebox build' to build."
		} else if err != nil {
			imageStatus = ui.StatusWarning
			imageNote = firstLine(err.Error())
		} else if rt.Capabilities().SupportsCommit {
			if recorded := projectProfile.GetImageDigest(rt.ID()); recorded != "" && currentDigest != "" && currentDigest != recorded {
				imageStatus = ui.StatusWarning
				imageNote = "Image has committed changes not in Dockerfile (rebuilding will overwrite them)"
			}
		}
	}
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Image", Value: imageName, Status: imageStatus, Note: imageNote},
	)

	// Profile path
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Profile", Value: collapsePath(projectProfile.Path)},
	)

	// Mods
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Mods", Value: fmt.Sprintf("%d", len(projectProfile.Mods))},
	)
	for _, m := range projectProfile.Mods {
		section.Items = append(section.Items,
			ui.StatusItem{Value: m, IsList: true, Indent: 1},
		)
	}

	// Dockerfile status
	dockerfilePath := projectProfile.DockerfilePath()
	var baseMods []string
	if globalProfile != nil {
		baseMods = globalProfile.Mods
	}
	section.Items = append(section.Items, getDockerfileStatusItems(projectProfile, dockerfilePath, func(mods []string) (string, error) {
		return generator.GenerateProject(mods, baseMods)
	})...)

	// Base image drift check for project profile
	if checkBaseImageDrift(projectProfile, rt) {
		section.Items = append(section.Items,
			ui.StatusItem{
				Value:  "Base image has changed since last build",
				Status: ui.StatusWarning,
				Indent: 1,
				Note:   "Run 'glovebox build' to rebuild.",
			},
		)
	}

	return section
}

func buildContainerSection(cwd string, rtErr error) ui.StatusSection {
	section := ui.StatusSection{Title: "Container"}

	// Workspace
	absPath, err := filepath.Abs(cwd)
	if err != nil {
		absPath = cwd
	}
	dirName := filepath.Base(absPath)
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Workspace", Value: fmt.Sprintf("%s → /%s", collapsePath(absPath), dirName)},
	)

	// Runtime
	if rt != nil {
		section.Items = append(section.Items,
			ui.StatusItem{Label: "Runtime", Value: rt.Name()},
		)
	}

	// Container name and status
	containerName := docker.ContainerName(cwd)
	section.Items = append(section.Items,
		ui.StatusItem{Label: "Container", Value: containerName},
	)

	if rt == nil {
		reason := "Container runtime unavailable"
		if rtErr != nil {
			reason = firstLine(rtErr.Error())
		}
		section.Items = append(section.Items,
			ui.StatusItem{Label: "Runtime", Value: reason, Status: ui.StatusWarning},
			ui.StatusItem{Label: "Status", Value: "Unknown", Status: ui.StatusWarning},
		)
	} else {
		state, inspectErr := rt.InspectContainer(containerName)
		if inspectErr != nil {
			section.Items = append(section.Items,
				ui.StatusItem{Label: "Status", Value: "Unknown", Status: ui.StatusWarning, Note: firstLine(inspectErr.Error())},
			)
		} else if state != nil && state.Exists {
			if state.Running {
				section.Items = append(section.Items,
					ui.StatusItem{Label: "Status", Value: "Running", Status: ui.StatusOK},
				)
			} else {
				section.Items = append(section.Items,
					ui.StatusItem{Label: "Status", Value: "Stopped (will resume on next run)", Status: ui.StatusOK},
				)
				// Check for uncommitted changes (only if runtime supports diff)
				changes, err := getContainerDiff(containerName)
				if err == nil {
					workspacePath := "/" + dirName
					persistPaths := agentstate.ParseMountPaths(state.Labels[runtime.PersistMountsLabel])
					if len(summarizeChangesWithMounts(changes, workspacePath, persistPaths)) > 0 {
						filtered := filterNoiseWithMounts(changes, workspacePath, persistPaths)
						section.Items = append(section.Items,
							ui.StatusItem{Label: "Changes", Value: fmt.Sprintf("%d uncommitted", len(filtered)), Status: ui.StatusWarning},
						)
					}
				}
			}

			// Check container image & passthrough_env staleness (applies to both running and stopped)
			imageName := "glovebox:base"
			if pp, err := profile.LoadProject(cwd); err == nil && pp != nil {
				imageName = pp.ImageName()
			}
			currentImageDigest, _ := rt.GetImageDigest(imageName)
			cDrift := checkContainerDrift(cwd, state, currentImageDigest)
			if cDrift.ImageStale {
				section.Items = append(section.Items,
					ui.StatusItem{
						Label:  "Image",
						Value:  fmt.Sprintf("Stale (created from an older %s)", imageName),
						Status: ui.StatusWarning,
						Note:   "Run 'glovebox run --fresh' or 'glovebox reset' to recreate.",
					},
				)
			}
			if cDrift.HasEnvDrift() {
				section.Items = append(section.Items,
					ui.StatusItem{
						Label:  "Env Drift",
						Value:  cDrift.FormatEnvSummary(),
						Status: ui.StatusWarning,
						Note:   "Run 'glovebox run --fresh' or 'glovebox reset' to recreate.",
					},
				)
			}
			if cDrift.HasStateDrift() {
				section.Items = append(section.Items,
					ui.StatusItem{
						Label:  "State Drift",
						Value:  cDrift.FormatStateSummary(),
						Status: ui.StatusWarning,
						Note:   "Run 'glovebox run --fresh' or 'glovebox reset' to recreate.",
					},
				)
			}
		} else {
			section.Items = append(section.Items,
				ui.StatusItem{Label: "Status", Value: "Will be created on first run", Status: ui.StatusInfo},
			)
		}
	}

	// Persisted agent state mounts
	if stateMounts, stateErr := resolveProjectStateMounts(absPath, false); stateErr != nil {
		section.Items = append(section.Items,
			ui.StatusItem{Label: "State", Value: firstLine(stateErr.Error()), Status: ui.StatusWarning},
		)
	} else if len(stateMounts) > 0 {
		mode := "shared"
		if stateMounts[0].Isolated {
			mode = "isolated"
		}
		section.Items = append(section.Items,
			ui.StatusItem{Label: "State", Value: fmt.Sprintf("%d persisted (%s)", len(stateMounts), mode)},
		)
		for _, m := range stateMounts {
			section.Items = append(section.Items,
				ui.StatusItem{
					Value:  fmt.Sprintf("%s → %s (%s)", collapsePath(m.HostPath), agentstate.DisplayContainerPath(m.ContainerPath), mode),
					IsList: true,
					Indent: 1,
					Status: ui.StatusOK,
				},
			)
		}
	}

	// Secrets from env files (~/.glovebox/env and <project>/.glovebox/env)
	envRes, envErr := envfile.Resolve(envfile.ResolveOptions{
		ProjectDir:    absPath,
		CheckWarnings: true,
		DisplayPath:   collapsePath,
	})
	if envErr != nil {
		section.Items = append(section.Items,
			ui.StatusItem{Label: "Secrets", Value: firstLine(envErr.Error()), Status: ui.StatusWarning},
		)
	} else {
		if len(envRes.FileVars) > 0 {
			section.Items = append(section.Items,
				ui.StatusItem{Label: "Secrets", Value: fmt.Sprintf("%d configured", len(envRes.FileVars))},
			)
			for _, v := range envRes.FileVars {
				section.Items = append(section.Items,
					ui.StatusItem{Value: v.String(), IsList: true, Indent: 1, Status: ui.StatusOK},
				)
			}
		}
		for _, w := range envRes.Warnings {
			section.Items = append(section.Items,
				ui.StatusItem{Value: w, Status: ui.StatusWarning, Indent: 1},
			)
		}
	}

	// Passthrough environment variables
	if envVars, err := profile.EffectivePassthroughEnv(cwd); err == nil && len(envVars) > 0 {
		section.Items = append(section.Items,
			ui.StatusItem{Label: "Passthrough", Value: fmt.Sprintf("%d configured", len(envVars))},
		)
		// Winning env sources for the names above; an env file (or a -e override, which
		// status itself cannot receive) outranks the host value, so don't claim the host
		// value is what the container sees.
		envSources := map[string]envfile.Source{}
		if envErr == nil && envRes != nil {
			envSources = envRes.Sources
		}
		for _, envName := range envVars {
			if src, ok := envSources[envName]; ok && src != envfile.SourceHost {
				section.Items = append(section.Items,
					ui.StatusItem{Value: fmt.Sprintf("%s (overridden by %s)", envName, src), IsList: true, Indent: 1, Status: ui.StatusOK},
				)
				continue
			}
			if os.Getenv(envName) != "" {
				section.Items = append(section.Items,
					ui.StatusItem{Value: envName + " (set on host)", IsList: true, Indent: 1, Status: ui.StatusOK},
				)
			} else {
				section.Items = append(section.Items,
					ui.StatusItem{Value: envName + " (not set on host)", IsList: true, Indent: 1, Status: ui.StatusWarning},
				)
			}
		}
	}

	return section
}

func getDockerfileStatusItems(p *profile.Profile, dockerfilePath string, generateFunc func([]string) (string, error)) []ui.StatusItem {
	var items []ui.StatusItem

	items = append(items,
		ui.StatusItem{Label: "Dockerfile", Value: collapsePath(dockerfilePath)},
	)

	// Check if Dockerfile exists and is readable
	if _, err := os.ReadFile(dockerfilePath); err != nil {
		if os.IsNotExist(err) {
			items = append(items,
				ui.StatusItem{Value: "Not generated", Status: ui.StatusWarning, Indent: 1},
			)
			return items
		}
		items = append(items,
			ui.StatusItem{Value: fmt.Sprintf("Error reading (%v)", err), Status: ui.StatusWarning, Indent: 1},
		)
		return items
	}

	// Check if we have build info
	if p.Build.DockerfileDigest == "" {
		items = append(items,
			ui.StatusItem{Value: "Exists but not tracked", Status: ui.StatusWarning, Indent: 1},
		)
		return items
	}

	expectedContent, genErr := generateFunc(p.Mods)
	if genErr != nil {
		expectedContent = ""
	}
	driftState := checkDockerfileDrift(p, expectedContent, rt)

	rebuildHint := "Run 'glovebox build' to rebuild."
	if p.IsGlobal {
		rebuildHint = "Run 'glovebox build --base' to rebuild."
	}

	switch driftState {
	case dockerfileUpToDate:
		items = append(items,
			ui.StatusItem{Value: "Up to date", Status: ui.StatusOK, Indent: 1},
		)
		if !p.Build.LastBuiltAt.IsZero() {
			items = append(items,
				ui.StatusItem{Value: fmt.Sprintf("Last built: %s", p.Build.LastBuiltAt.Local().Format("2006-01-02 15:04:05 MST")), Status: ui.StatusInfo, Indent: 1},
			)
		}
	case dockerfileImageBehind:
		items = append(items,
			ui.StatusItem{
				Value:  "Dockerfile regenerated; image not rebuilt",
				Status: ui.StatusWarning,
				Indent: 1,
				Note:   rebuildHint,
			},
		)
	case dockerfileProfileChanged:
		items = append(items,
			ui.StatusItem{
				Value:  "Profile has changed since last build",
				Status: ui.StatusWarning,
				Indent: 1,
				Note:   rebuildHint,
			},
		)
	case dockerfileModified:
		items = append(items,
			ui.StatusItem{
				Value:  "Modified since generation",
				Status: ui.StatusWarning,
				Indent: 1,
				Note:   rebuildHint,
			},
		)
	}

	return items
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}
