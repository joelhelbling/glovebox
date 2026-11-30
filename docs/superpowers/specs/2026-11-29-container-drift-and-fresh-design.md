# Container Drift Detection, Commit-Overwrite Protection, and `run --fresh` / `--rm`

**Branch:** `feature/container-drift-and-fresh` (PR 3)
**Status:** Approved for implementation (all review items and sign-off conditions folded in)

## Context

Glovebox manages three layers of state:

1. **Profiles & Dockerfiles** (`~/.glovebox/profile.yaml`, `.glovebox/profile.yaml`, and their generated Dockerfiles)
2. **Images** (`glovebox:base` and `glovebox:<dir>-<hash>`), which may be built via `glovebox build` or updated in place via `glovebox commit` (Docker)
3. **Persistent containers** (`glovebox-<dir>-<hash>`), which capture an image digest and `passthrough_env` values at creation time

Today these layers can silently drift out of sync:

- Running `glovebox build` after `glovebox commit` silently overwrites committed image layers.
- Editing a profile (e.g., `glovebox add ...`) or its Dockerfile and running `glovebox run` silently enters the old image/container with no warning.
- Rebuilding or committing an image leaves existing persistent containers (including sibling projects sharing `glovebox:base`) running against an older image snapshot or stale `passthrough_env` values, with no indication in `glovebox run` or `glovebox status`.
- There is no one-step way to recreate a container (`--fresh`) or launch a disposable session without touching the project's persistent container (`--rm`).

This spec defines four cohesive improvements to make drift visible and lifecycle transitions safe across both Docker and Apple Containers.

### Out of Scope for PR 3

- Ad-hoc environment overrides (`glovebox run -e KEY=VAL`) and custom command execution (`glovebox run -- <cmd>`) are explicitly out of scope for PR 3.

---

## 1. Per-Runtime Build Metadata & Commit-Overwrite Protection (`glovebox build`)

### 1.1 Runtime Identifier & Profile Schema

Add a stable lowercase runtime identifier `ID() string` to `runtime.Runtime` (`"docker"` for `DockerRuntime`, `"apple"` for `AppleRuntime` — matching `--runtime` and `GLOVEBOX_RUNTIME`).

Update `profile.BuildInfo` in `internal/profile/profile.go` to store image and base digests **per runtime**:

```go
type BuildInfo struct {
	LastBuiltAt      time.Time         `yaml:"last_built_at,omitempty"`
	DockerfileDigest string            `yaml:"dockerfile_digest,omitempty"`
	ImageName        string            `yaml:"image_name,omitempty"`
	ImageDigests     map[string]string `yaml:"image_digests,omitempty"` // Keyed by runtime ID ("apple", "docker")
	BaseDigests      map[string]string `yaml:"base_digests,omitempty"`  // For project profiles, keyed by runtime ID
	BaseDigest       string            `yaml:"base_digest,omitempty"`   // Legacy single-runtime field (migration only)
	ContentHash      string            `yaml:"content_hash,omitempty"`  // Hash of mods list to detect manual edits
}
```

#### Migration & Cross-Runtime Safety

Docker and Apple Containers maintain completely independent image stores and produce different `sha256:<64-hex>` digests for the same Dockerfile (and use the same string format, so a legacy `base_digest` value cannot be attributed to a specific runtime by format alone).

Helper methods on `*profile.Profile`:
- `GetImageDigest(rtID string) string`: returns `p.Build.ImageDigests[rtID]` (empty if absent).
- `SetImageDigest(rtID, d string)`: initializes `p.Build.ImageDigests` if nil and stores `d`.
- `GetBaseDigest(rtID string) string`: returns `p.Build.BaseDigests[rtID]` (empty if absent).
- `SetBaseDigest(rtID, d string)`: initializes `p.Build.BaseDigests` if nil, stores `d`, and clears legacy `p.Build.BaseDigest = ""`.

When the entry for the active runtime is missing (`""`), treat it as **unknown**: skip the overwrite or base-drift check on this runtime (no false warnings when switching runtimes or upgrading a legacy profile) and record the runtime's digest on the next build.

### 1.2 Recording Invariant: `build` Updates `ImageDigests`, `commit` Does Not

- **`cmd/build.go`**: After a successful `rt.BuildImage(...)`, query `rt.GetImageDigest(imageName)` and store the result via `p.SetImageDigest(rt.ID(), builtDigest)` before calling `p.Save()`.
- **`cmd/commit.go`**: **Must NOT update `p.Build.ImageDigests`.**
  - **Why:** `p.Build.ImageDigests[rtID]` represents the digest last produced from the Dockerfile by `glovebox build` on that runtime. When `glovebox commit` retags `imageName` with a new layer, the runtime's current digest for `imageName` diverges from `p.Build.ImageDigests[rtID]`. That mismatch is what lets a subsequent `glovebox build` detect that rebuilding will overwrite committed changes.
- **`--generate-only`**: Does not build an image, so it must neither trigger overwrite prompts nor alter `p.Build.ImageDigests` or `p.Build.BaseDigests`.

### 1.3 Fixing `AppleRuntime.GetImageDigest` (`internal/runtime/apple.go`)

In Apple `container` CLI 1.7.1, `container image inspect <name>` returns:

```json
[
  {
    "configuration": {
      "descriptor": {
        "digest": "sha256:6e01a9d9..."
      },
      "name": "docker.io/library/glovebox:glovebox-c807ead"
    },
    "id": "6e01a9d9..."
  }
]
```

Currently `AppleRuntime.GetImageDigest` only unmarshals `index.digest` (pre-1.0 CLI format), silently returning `"", nil` on CLI 1.7.1. Extract a testable parser `parseImageDigest(output []byte) (string, error)` that checks fields in order:

1. `images[0].Configuration.Descriptor.Digest` (container CLI 1.x — matches `container inspect`'s `configuration.image.descriptor.digest`)
2. `images[0].Index.Digest` (legacy pre-1.0 container CLI)
3. `images[0].ID` (fallback; if non-empty and missing a `:` algorithm prefix, normalize to `"sha256:" + id`)

Return `fmt.Errorf("%w: %s", ErrImageNotFound, name)` when the image does not exist (exit non-zero with `"not found"` case-insensitive in combined/stderr output, OR exit 0 with empty array `[]`), return an error if all candidate digest fields are empty on a non-empty entry, and return the underlying error directly for other failures (e.g., daemon/service unavailable).

### 1.4 Build Flow, Overwrite Prompt, and Non-Zero Abort (`cmd/build.go`, `cmd/root.go`)

Define a sentinel error `var ErrAborted = errors.New("aborted")` in `cmd/` so declined or EOF interactive prompts exit non-zero for scripts and CI. In `Execute()` (`cmd/root.go`), when `errors.Is(err, ErrAborted)`, skip printing `err` to `os.Stderr` (since `Aborted.` was already printed) and still call `os.Exit(1)`.

Also migrate `buildProjectImage` (`cmd/build.go`) to compare `p.GetBaseDigest(rt.ID())` (instead of legacy `p.Build.BaseDigest`) when printing `"Base image has changed since last build"`, so legacy `BaseDigest` has no remaining readers and is cleared via `p.SetBaseDigest(rt.ID(), baseDigest)` after the next successful build.

Check for image divergence **before** writing the Dockerfile or saving `profile.yaml` so aborting is a clean no-op:

1. In `buildImage(p, dockerfilePath, imageName, newContent, baseDigest)`:
   - If `!buildGenerate && !buildForce && rt != nil`:
     - `recordedDigest := p.GetImageDigest(rt.ID())`
     - If `recordedDigest != ""`:
       - Fetch `currentDigest, err := rt.GetImageDigest(imageName)` directly (no separate `ImageExists` call).
       - If `errors.Is(err, runtime.ErrImageNotFound)`: image does not exist yet -> proceed without warning.
       - Else if `err != nil`: print a yellow warning (`Warning: could not inspect current image digest: %v`) and proceed (fail open so an inspect glitch cannot lock users out of `build`).
       - Else if `currentDigest != "" && currentDigest != recordedDigest`:
         - Print warning tailored to runtime capabilities:
           - When `rt.Capabilities().SupportsCommit` is `true`:
             ```
             ⚠ Image <imageName> has been modified since the last 'glovebox build' (e.g., via 'glovebox commit').
               Rebuilding from the Dockerfile will overwrite those committed changes.

             To preserve your changes permanently across rebuilds:
               1. Run: glovebox mod create <name>      (creates custom/<name>.yaml)
               2. Put your changes in run_as_root / run_as_user / env
               3. Run: glovebox add custom/<name>
               4. Run: glovebox build
             ```
             *(Also update the existing externally-modified Dockerfile guidance in `cmd/build.go` to use these exact same 4 steps instead of mentioning non-existent `apt_packages`.)*
           - When `rt.Capabilities().SupportsCommit` is `false` (e.g., Apple Containers):
             ```
             ⚠ Image <imageName> has changed since the last 'glovebox build'.
               Rebuilding from the Dockerfile will replace the current image.
             ```
         - Prompt: `Proceed with rebuild? [y/N]: `
         - Default is **No**: any answer other than `y` / `yes`, including empty input or `io.EOF`, prints `Aborted.` and returns `ErrAborted` (non-zero exit) without modifying the Dockerfile or profile.
2. Run existing Dockerfile up-to-date / external-modification logic (Cases 1, 2, 3), determining `effectiveDigest` (`newDigest` when generated/up-to-date, `existingDigest` when `[k]eep`).
3. If `buildGenerate`:
   - Write Dockerfile (if regenerating), update `p.UpdateBuildInfo(effectiveDigest)` and `p.Build.ImageName = imageName`, `p.Save()`, and return `nil`.
4. If `!buildGenerate`:
   - Write Dockerfile (if regenerating).
   - Call `runImageBuild(dockerfilePath, imageName)`. If the build fails, return the error **without** saving updated `DockerfileDigest`, `BaseDigests`, or `ImageDigests` to `p` (so `gb status` / `gb run` continue to reflect that the image has not been rebuilt, and the next `gb build` hits Case 1 and retries cleanly).
   - After `runImageBuild` succeeds:
     - Fetch `builtDigest, err := rt.GetImageDigest(imageName)` (if `err != nil`, print warning rather than failing a completed build).
     - Update `p.UpdateBuildInfo(effectiveDigest)`, `p.Build.ImageName = imageName`.
     - If `builtDigest != ""`: `p.SetImageDigest(rt.ID(), builtDigest)`.
     - If `baseDigest != ""`: `p.SetBaseDigest(rt.ID(), baseDigest)` (which also clears legacy `p.Build.BaseDigest`).
     - Call `p.Save()`. (This also fixes the existing Case 1 gap where `BaseDigest` / `LastBuiltAt` were not saved when the Dockerfile was unchanged.)

### 1.5 Committed-Change Visibility in `glovebox status` (`cmd/status.go`)

In `buildBaseSection` and `buildProjectSection`, when `rt != nil && rt.Capabilities().SupportsCommit` and the image exists:
- Compare `currentDigest` (from `rt.GetImageDigest(imageName)`) against `recorded := p.GetImageDigest(rt.ID())`.
- If `recorded != "" && currentDigest != "" && currentDigest != recorded`:
  - Set the Image `StatusItem` to `Status: ui.StatusWarning` with `Note: "Image has committed changes not in Dockerfile (rebuilding will overwrite them)"`.

---

## 2. Profile & Dockerfile Drift Detection (`glovebox run` & `glovebox status`)

### 2.1 Shared Drift Helper (`cmd/drift.go`)

Extract profile drift checks into a shared helper in `cmd/drift.go` reused by both `cmd/run.go` and `cmd/status.go`:

- **`checkDockerfileDrift(p *profile.Profile, expectedContent string) (profileChanged bool, fileModified bool)`**:
  - If `p == nil || p.Build.DockerfileDigest == ""`: returns `false, false` (unbuilt/untracked).
  - `profileChanged = digest.Calculate(expectedContent) != p.Build.DockerfileDigest`
  - If `currentFileDigest, err := digest.CalculateFile(p.DockerfilePath()); err == nil`:
    `fileModified = currentFileDigest != p.Build.DockerfileDigest`
- **`checkBaseImageDrift(projectProfile *profile.Profile, r runtime.Runtime) bool`**:
  - Returns `false` if `projectProfile == nil || r == nil`.
  - `recordedBase := projectProfile.GetBaseDigest(r.ID())`
  - If `recordedBase == ""`: returns `false` (unknown on this runtime — no cross-runtime false warning).
  - Calls `currentBase, err := r.GetImageDigest("glovebox:base")` directly (avoids a separate `ImageExists` CLI call); returns `err == nil && currentBase != "" && currentBase != recordedBase`.
- **`collectProfileDriftWarnings(projectDir string, r runtime.Runtime) []string`**:
  - Loads `globalProfile` and `projectProfile`; both profile-load errors and `generator` errors are non-fatal (skip the affected check so a drift check never blocks `glovebox run`).
  - **When `projectProfile != nil`**:
    - Checks project profile/Dockerfile via `generator.GenerateProject(projectProfile.Mods, baseMods)` and `checkDockerfileDrift` -> `(projProfileChanged, projFileModified)`.
    - Checks global profile/Dockerfile via `generator.GenerateBase(globalProfile.Mods)` and `checkDockerfileDrift` -> `(baseProfileChanged, baseFileModified)`.
    - Checks base image digest drift via `checkBaseImageDrift(projectProfile, r)` -> `baseImageChanged`.
    - Emits distinct, unambiguous, non-duplicated warnings:
      - If `baseProfileChanged`:
        `Base profile has changed since the base image was last built. Run "glovebox build --base" (and then "glovebox build") to update the image.`
      - Else if `baseFileModified`:
        `Base Dockerfile has been modified since last generation. Run "glovebox build --base" (and then "glovebox build") to rebuild.`
      - If `projProfileChanged`:
        `Project profile has changed since the project image was last built. Run "glovebox build" to update the image.`
      - Else if `projFileModified`:
        `Project Dockerfile has been modified since last generation. Run "glovebox build" to rebuild.`
      - Else if `baseImageChanged` (only when no project-level warning already told the user to run `glovebox build`):
        `Base image glovebox:base has changed since this project image was built. Run "glovebox build" to update the image.`
  - **When `projectProfile == nil` (using `glovebox:base`)**:
    - Checks global profile/Dockerfile via `generator.GenerateBase(globalProfile.Mods)` and `checkDockerfileDrift` -> `(baseProfileChanged, baseFileModified)`.
    - If `baseProfileChanged`:
      `Base profile has changed since the base image was last built. Run "glovebox build --base" to update the image.`
    - Else if `baseFileModified`:
      `Base Dockerfile has been modified since last generation. Run "glovebox build --base" to rebuild.`

### 2.2 Behavior in `cmd/run.go`

- After `determineImage(absPath)` and `banner.Print(...)`, print any warnings returned by `collectProfileDriftWarnings(absPath, rt)` using `ui.NewPrompt().RenderWarning(msg)` (`│ ⚠ <msg>` in yellow, matching the banner's vertical bar styling).
- Runs for all `glovebox run` modes (normal, `--fresh`, `--rm`), because the image being launched is out of date regardless of whether the container is new.
- **No auto-rebuild**: `glovebox run` never auto-rebuilds an existing image and never prompts with a default-Yes rebuild, ensuring committed image layers are never accidentally overwritten.

### 2.3 Consistency in `cmd/status.go`

- Reuse `checkDockerfileDrift` inside `getDockerfileStatusItems` (preserving existing `StatusItem` text and behavior).
- In `buildProjectSection`, also call `checkBaseImageDrift(projectProfile, rt)` and, when true, add:
  ```go
  ui.StatusItem{
      Value:  "Base image has changed since last build",
      Status: ui.StatusWarning,
      Indent: 1,
      Note:   "Run 'glovebox build' to rebuild.",
  }
  ```

---

## 3. Stale Container Detection via `InspectContainer` (`glovebox run` & `glovebox status`)

### 3.1 Single `InspectContainer` Method & Container Labels (`internal/runtime/runtime.go`)

Add a single container inspection method and `ContainerState` struct to `runtime.Runtime` (replacing separate exists/running/digest/env/label CLI calls), plus `Labels` and `Remove` on `RunConfig`:

```go
// ErrImageNotFound is returned by GetImageDigest when the requested image does not exist.
var ErrImageNotFound = errors.New("image not found")

const PassthroughEnvLabel = "glovebox.passthrough_env"

// ContainerState holds the runtime state and metadata returned by InspectContainer.
type ContainerState struct {
	Exists      bool
	Running     bool
	ImageDigest string
	Env         map[string]string
	Labels      map[string]string
}

type Runtime interface {
	ID() string
	Name() string
	// ... existing image & container lifecycle methods ...
	InspectContainer(name string) (*ContainerState, error)
	Diff(name string) ([]FileDiff, error)
	Commit(containerName, imageName string) error
	Capabilities() Capabilities
}

type RunConfig struct {
	ContainerName string
	ImageName     string
	HostPath      string
	WorkspacePath string
	Env           map[string]string // Pre-resolved key=value pairs
	Labels        map[string]string // Key=value container labels (--label)
	Hostname      string            // Docker: --hostname flag. Apple Containers: ignored (--name sets hostname).
	Remove        bool              // Pass --rm so the runtime removes the container on exit
}
```

- Existing `ContainerExists` and `ContainerRunning` remain on `Runtime` for simpler callers (`commit.go`, `reset.go`, `diff.go`, `clean.go`).
- `cmd/run.go` and `cmd/status.go` call `InspectContainer(containerName)` **once** to retrieve `Exists`, `Running`, `ImageDigest`, `Env`, and `Labels` in a single CLI invocation.
- When the container does not exist, `InspectContainer` returns `&ContainerState{Exists: false}, nil`. Real runtime/daemon failures return `nil, err`.
- Update `stubRuntime` in `cmd/status_test.go` to implement `ID()` and `InspectContainer(name)`.

### 3.2 Docker Implementation (`internal/runtime/docker.go`)

- **`ID() string`**: returns `"docker"`.
- **`buildRunArgs(cfg RunConfig)`**:
  - When `cfg.Remove` is true, include `"--rm"`.
  - Emit `--label key=value` for each entry in `cfg.Labels`, sorted by key for deterministic output.
- **`GetImageDigest(name string) (string, error)`**:
  - Runs `docker image inspect --format {{.Id}} <name>` (capturing stderr/combined output on error).
  - If the command fails and output indicates a missing image (`"No such image"` or `"not found"`, case-insensitive), returns `fmt.Errorf("%w: %s", ErrImageNotFound, name)`. Any other failure (e.g., daemon unreachable) is returned directly.
- **`InspectContainer(name string) (*ContainerState, error)`**:
  - Runs a single `docker container inspect <name>` command.
  - If the command exits non-zero and stderr/output indicates missing container (`"No such container"` or `"No such object"`, case-insensitive), returns `&ContainerState{Exists: false}, nil`. Otherwise returns `nil, err`.
  - Parses JSON via a pure helper `parseDockerContainerInspect(output []byte) (*ContainerState, error)`:
    - `Exists: true`
    - `Running: containers[0].State.Running`
    - `ImageDigest: containers[0].Image` (`"sha256:..."`, identical format to `GetImageDigest`'s `{{.Id}}`)
    - `Env: parseEnvList(containers[0].Config.Env)`
    - `Labels: containers[0].Config.Labels` (non-nil map)

### 3.3 Apple Containers Implementation (`internal/runtime/apple.go`)

Verified against live `container` CLI 1.7.1 output:
- `container run --help` confirms `-l, --label <label>` and `--rm, --remove`.
- `container image inspect <image>` -> `configuration.descriptor.digest` = `"sha256:6e01a9d9..."`.
- `container inspect <missing>` exits 1 with `Error: container not found: <name>` on CLI 1.7.1 (older versions exited 0 with `[]`).
- `container inspect <container>` ->
  - `status` = `{"state": "running"|"stopped"}` (or legacy `"running"|"stopped"`)
  - `configuration.image.descriptor.digest` = `"sha256:6e01a9d9..."`
  - `configuration.initProcess.environment` = `["KEY=VALUE", ...]`
  - `configuration.labels` = `{"glovebox.passthrough_env": "..."}`

Implement:
- **`ID() string`**: returns `"apple"`.
- **`GetImageDigest(name string) (string, error)`**:
  - Runs `container image inspect <name>` (capturing stderr/combined output on error).
  - If the command fails with `"not found"` (case-insensitive) in output, OR exits 0 with `[]`, returns `fmt.Errorf("%w: %s", ErrImageNotFound, name)`. Any other failure is returned directly.
- **`buildRunArgs(cfg RunConfig)`**:
  - When `cfg.Remove` is true, include `"--rm"`.
  - Emit `--label key=value` for each entry in `cfg.Labels`, sorted by key.
- **`InspectContainer(name string) (*ContainerState, error)`**:
  - Runs a single `container inspect <name>` command (capturing stderr/combined output on error).
  - Handles **both** missing-container behaviors:
    - Exit non-zero with `"not found"` (case-insensitive) in output (e.g., CLI 1.7.1 `Error: container not found: <name>`) -> returns `&ContainerState{Exists: false}, nil`.
    - Exit 0 with empty JSON array `[]` (older CLI versions) -> returns `&ContainerState{Exists: false}, nil`.
    - Any other error -> returns `nil, err`.
  - Passes valid JSON output to pure helper `parseAppleContainerInspect(output []byte) (*ContainerState, error)`:
    - Extracts `Running` (reusing `parseContainerStatus` for both object and legacy string forms), `ImageDigest` (`configuration.image.descriptor.digest`), `Env` (`parseEnvList(configuration.initProcess.environment)`), and `Labels` (`configuration.labels`).

### 3.4 Stamping `glovebox.passthrough_env` & Bidirectional Env Staleness

#### At Container Creation (`cmd/run.go`)

When creating a container in `createAndStartContainerWithEnv`:
- Collect the sorted list of effective `passthrough_env` key names that were non-empty on the host and injected into `RunConfig.Env`.
- Always stamp `RunConfig.Labels[runtime.PassthroughEnvLabel] = strings.Join(injectedKeys, ",")` — even when `injectedKeys` is empty (`""`).
  - **Why always stamp:** Presence of the label key distinguishes a PR 3+ container created with zero passthrough vars (`Labels["glovebox.passthrough_env"] == ""`) from a legacy container created before PR 3 (label key absent).

#### Staleness Detection (`cmd/drift.go`)

```go
type containerDrift struct {
	ImageStale   bool
	AddedEnv     []string // in current host-set passthrough_env, missing from container
	RemovedEnv   []string // in container's glovebox.passthrough_env label, no longer in profile or unset on host
	ChangedEnv   []string // in both, but host value != container env value
}

func (d containerDrift) HasEnvDrift() bool {
	return len(d.AddedEnv) > 0 || len(d.RemovedEnv) > 0 || len(d.ChangedEnv) > 0
}

func checkContainerDrift(projectDir string, state *runtime.ContainerState, currentImageDigest string) containerDrift
```

Note that `checkContainerDrift` takes the already-fetched `*runtime.ContainerState` and `currentImageDigest` — it makes **zero** CLI calls!

1. **Image staleness**:
   - `ImageStale = (state.ImageDigest != "" && currentImageDigest != "" && state.ImageDigest != currentImageDigest)`.
   - **Multi-project `glovebox:base` scenario**: When Project A runs `glovebox commit` on `glovebox:base`, `cmd/commit.go` removes Project A's container (so Project A starts fresh next run). Project B still has a container whose `state.ImageDigest` is the pre-commit digest while `currentImageDigest` is the post-commit digest, so Project B accurately warns that its container is using an older `glovebox:base`. Same holds after `glovebox build --base` or `glovebox build`.
2. **Bidirectional `passthrough_env` staleness**:
   - Compute `desiredEnv`: map of `key -> os.Getenv(key)` for every `key` in `profile.EffectivePassthroughEnv(projectDir)` where `os.Getenv(key) != ""`.
   - Check `labelVal, hasLabel := state.Labels[runtime.PassthroughEnvLabel]`:
     - **With label (`hasLabel == true`)**:
       - Parse `stampedKeys` from comma-separated `labelVal` (empty set when `labelVal == ""`).
       - For each `k, hostVal` in `desiredEnv` (sorted):
         - If `k` is not in `stampedKeys` (or not in `state.Env`): append `k` to `AddedEnv`.
         - Else if `state.Env[k] != hostVal`: append `k` to `ChangedEnv`.
       - For each `k` in `stampedKeys` (sorted):
         - If `k` is not in `desiredEnv` (removed from `passthrough_env` OR unset on host): append `k` to `RemovedEnv`.
     - **Legacy fallback (`hasLabel == false`)**:
       - One-direction check only (avoids false positives against image-defined env vars like `EDITOR` or `PATH`):
       - For each `k, hostVal` in `desiredEnv` (sorted):
         - If `cVal, ok := state.Env[k]; !ok`: append `k` to `AddedEnv`.
         - Else if `cVal != hostVal`: append `k` to `ChangedEnv`.
   - **Security invariant**: Never print env var values in warnings or status output — only variable names (formatted e.g. `added: FOO; removed: BAR; changed: BAZ`).

### 3.5 Surface in `cmd/status.go` and `cmd/run.go`

- **`cmd/status.go` (`buildContainerSection`)**:
  - Uses a single `state, err := rt.InspectContainer(containerName)` call instead of `ContainerExists` + `ContainerRunning`.
  - Resolves effective `imageName` for `cwd` (project profile's `ImageName()` if present, else `"glovebox:base"`), and obtains `currentImageDigest` (passed from `runStatus` where `buildBaseSection`/`buildProjectSection` already inspected the image, avoiding duplicate `GetImageDigest` calls; falls back to `rt.GetImageDigest(imageName)` if empty so direct test callers of `buildContainerSection(cwd, rtErr)` remain compatible).
  - Whenever `state != nil && state.Exists` (applies to **both** Running and Stopped containers):
    - Call `drift := checkContainerDrift(cwd, state, currentImageDigest)`.
    - If `drift.ImageStale`:
      ```go
      ui.StatusItem{
          Label:  "Image",
          Value:  fmt.Sprintf("Stale (created from an older %s)", imageName),
          Status: ui.StatusWarning,
          Note:   "Run 'glovebox run --fresh' or 'glovebox reset' to recreate.",
      }
      ```
    - If `drift.HasEnvDrift()`:
      ```go
      ui.StatusItem{
          Label:  "Env Drift",
          Value:  drift.FormatEnvSummary(), // e.g. "added: FOO; removed: BAR; changed: BAZ"
          Status: ui.StatusWarning,
          Note:   "Run 'glovebox run --fresh' or 'glovebox reset' to recreate.",
      }
      ```
- **`cmd/run.go` (`runRun`)**:
  - When `state.Exists && !runFresh && !runRM`:
    - Call `drift := checkContainerDrift(absPath, state, imageDigest)`.
    - Print warnings via `prompt.RenderWarning(...)` right after the banner (before attaching or starting):
      - If `drift.ImageStale`:
        `Container was created from an older version of <imageName>. Run "glovebox run --fresh" or "glovebox reset" to recreate it.`
      - If `drift.HasEnvDrift()`:
        `Container environment is out of date (<summary>). Run "glovebox run --fresh" or "glovebox reset" to recreate it.`
  - Skipped when `--fresh` or `--rm` is set because a new container is being created from the current image and host environment.

### 3.6 CLI Invocation Budget for Plain `glovebox run`

By consolidating `ContainerExists` + `ContainerRunning` + digest + env + labels into a single `InspectContainer` call, and having `determineImage` return `(imageName, imageDigest, error)` via a single `GetImageDigest` call (auto-building **only** when `errors.Is(err, runtime.ErrImageNotFound)` and surfacing any other runtime error directly), plain `glovebox run` adds **zero** net CLI overhead:

| Pre-start Operation | Before PR 3 | After PR 3 (base image) | After PR 3 (project profile w/ `BaseDigests[rtID]`) |
|---|---|---|---|
| Runtime detection (`ensureRuntime`) | 1 (`container --version` / `docker info`) | 1 | 1 |
| Target image check + digest (`determineImage`) | 1 (`ImageExists`) | 1 (`GetImageDigest`) | 1 (`GetImageDigest`) |
| Container state (`Exists`, `Running`, digest, env, labels) | 2 (`ContainerExists` + `ContainerRunning`) | 1 (`InspectContainer`) | 1 (`InspectContainer`) |
| Base image drift check (`glovebox:base`) | 0 | 0 | 1 (`GetImageDigest`) |
| **Total pre-start CLI invocations** | **4** | **3 (-1 fewer)** | **4 (+0 net)** |

*(Followed as before by 1 `StartInteractive` / `RunInteractive` / `Attach` call, and on Docker 1 `Diff` call on exit.)*

---

## 4. `glovebox run --fresh` and `glovebox run --rm`

### 4.1 CLI Flags (`cmd/run.go`)

```go
var (
	runFresh bool
	runRM    bool
	runYes   bool
)

func init() {
	runCmd.Flags().BoolVar(&runFresh, "fresh", false, "Recreate the project's persistent container from the current image")
	runCmd.Flags().BoolVar(&runRM, "rm", false, "Run an ephemeral container that is automatically removed on exit")
	runCmd.Flags().BoolVarP(&runYes, "yes", "y", false, "Skip confirmation prompts (e.g., when using --fresh)")
	runCmd.MarkFlagsMutuallyExclusive("fresh", "rm")
	rootCmd.AddCommand(runCmd)
}
```

Also guard `if runFresh && runRM { return fmt.Errorf("--fresh and --rm cannot be used together") }` at the start of `runRun` so direct unit-test invocations get the same validation.

### 4.2 `--fresh`: Recreate Persistent Container

Executed in `runRun` after resolving `absPath`, `imageName`, `containerName`, `workspacePath`, and calling `state, err := rt.InspectContainer(containerName)`:

1. If `runFresh && state.Exists`:
   - If `state.Running`:
     return error: `container %s is currently running; exit the running session before using --fresh`
   - **Safety check (prompt whenever Glovebox cannot prove the container is clean, unless `-y` / `--yes` is set):**
     - If `!runYes`:
       - If `rt.Capabilities().SupportsDiff`:
         - Call `changes, err := getContainerDiff(containerName)`.
         - If `err != nil`:
           - Print yellow warning (`Warning: could not check container for uncommitted changes: %v`) and prompt `Discard existing container and start fresh? [y/N]: `. If declined or `io.EOF`, print `Aborted.` and return `ErrAborted`.
         - Else compute `summary := summarizeChanges(changes, workspacePath)`.
         - If `len(summary) > 0`:
           - Print the uncommitted changes summary.
           - Prompt: `Discard uncommitted changes and start fresh? [y/N]: `
           - Default is **No**: any answer other than `y` / `yes`, including empty input or `io.EOF`, prints `Aborted.` and returns `ErrAborted` (non-zero exit), leaving the container intact.
         - If `len(summary) == 0`: container is proven clean -> proceed without prompting.
       - If `!rt.Capabilities().SupportsDiff` (e.g., Apple Containers, where filesystem diff is unavailable and Glovebox cannot prove the container has no uncommitted changes):
         - Print notice: `⚠ Cannot inspect uncommitted changes on <rt.Name()>.`
         - Prompt: `Discard existing container and start fresh? [y/N]: `
         - Default is **No**: any answer other than `y` / `yes`, including empty input or `io.EOF`, prints `Aborted.` and returns `ErrAborted` (non-zero exit), leaving the container intact.
     - If `runYes`: skip the diff/confirmation prompt and proceed directly to removal.
   - Remove the stopped container: `if err := rt.RemoveContainer(containerName); err != nil { return fmt.Errorf("removing container: %w", err) }`.
   - Reset `state = &runtime.ContainerState{Exists: false}`.
2. If `runFresh && !state.Exists`:
   - No-op on removal (no prompt); continue directly to creating the new persistent container.
3. Banner shows `ContainerStatus: "new"` and displays the active `PassthroughEnv` vars.
4. Creates and starts the new persistent container (stamping the `glovebox.passthrough_env` label), and runs `handlePostExit` normally upon exit.

### 4.3 `--rm`: Ephemeral Container

1. **Distinct ephemeral container name (`internal/docker/docker.go`)**:
   - Add `EphemeralContainerName(dir string, pid int) string` returning `fmt.Sprintf("%s-ephemeral-%d", ContainerName(dir), pid)`.
   - Keeps the `glovebox-` prefix (so `glovebox clean --all` discovers any orphan after a crash) while never colliding with or touching the persistent container `glovebox-<dir>-<hash>` (even when the persistent container is stopped or running).
2. **`cmd/run.go` behavior when `runRM` is true**:
   - Use `containerName = docker.EphemeralContainerName(absPath, os.Getpid())`.
   - Do **not** call `InspectContainer` on the persistent container, do **not** run stale-container checks, and do **not** attach to or remove the persistent container.
   - Compute `passthroughVars` as for a new container.
   - Display banner with `ContainerStatus: "ephemeral"` (and any profile drift warnings from Section 2).
   - Call `createAndStartContainerWithEnv(..., remove=true)` passing `Remove: true` in `runtime.RunConfig` (`--rm` on both Docker and Apple Containers).
   - **Skip `handlePostExit`**: return `nil` directly after `RunInteractive` exits (the container has already been removed by `--rm`, so `Diff` and commit/reset hints do not apply).

---

## 5. Prompt Helper for Testability

Extract `confirmPromptFrom(r io.Reader) bool` (with existing `confirmPrompt()` in `cmd/clean.go` delegating to `confirmPromptFrom(promptReader)`, where `promptReader io.Reader = os.Stdin` is a package-level variable overridable in tests).

- When `ReadString('\n')` returns an error (including `io.EOF` with no `y`/`yes`), `confirmPromptFrom` returns `false`.
- All destructive confirmation callers — `cmd/build.go` (commit-overwrite prompt, bypassed via `--force`) and `cmd/run.go` (`--fresh` discard prompt on both diff-capable runtimes with changes/errors and non-diff runtimes like Apple Containers, bypassed via `-y` / `--yes`) — return `ErrAborted` on `false` so non-interactive/declined invocations exit non-zero.

---

## 6. File Change Summary

| File | Changes |
|------|---------|
| `internal/profile/profile.go` | Add `ImageDigests` and `BaseDigests` maps to `BuildInfo` (retain `BaseDigest` for legacy migration); add `GetImageDigest`/`SetImageDigest`/`GetBaseDigest`/`SetBaseDigest` helpers |
| `internal/runtime/runtime.go` | Add `ID() string`, `InspectContainer(name string) (*ContainerState, error)`, `ContainerState`, `PassthroughEnvLabel`; add `Labels map[string]string` and `Remove bool` to `RunConfig`; add shared `parseEnvList` helper |
| `internal/runtime/docker.go` | Implement `ID()`, `InspectContainer` via `parseDockerContainerInspect`; emit `--rm` and `--label` in `buildRunArgs` |
| `internal/runtime/apple.go` | Implement `ID()`; fix `GetImageDigest` via `parseImageDigest` (1.x + legacy + `id` fallback); implement `InspectContainer` via `parseAppleContainerInspect`; emit `--rm` and `--label` in `buildRunArgs` |
| `internal/docker/docker.go` | Add `EphemeralContainerName(dir string, pid int) string` |
| `cmd/drift.go` (new) | Shared `ErrAborted`, `checkDockerfileDrift`, `checkBaseImageDrift`, `collectProfileDriftWarnings`, `checkContainerDrift`, `containerDrift.FormatEnvSummary` |
| `cmd/build.go` | Per-runtime commit-overwrite check + capability-aware warning + custom-mod guidance + `[y/N]` prompt returning `ErrAborted` on decline/EOF; record `ImageDigests[rt.ID()]` & `BaseDigests[rt.ID()]` only after successful `rt.BuildImage` |
| `cmd/run.go` | Add `--fresh`, `--rm` (mutually exclusive), and `-y`/`--yes` flags; use `InspectContainer` + `determineImage` returning digest (preserving CLI call budget); stamp `glovebox.passthrough_env` label; print profile/Dockerfile drift & stale-container warnings; implement `--fresh` (prompting whenever cleanliness cannot be proven unless `-y`/`--yes`, returning `ErrAborted` on decline/EOF) and `--rm` (ephemeral name, `Remove: true`, skip `handlePostExit`) |
| `cmd/status.go` | Reuse `checkDockerfileDrift` and `checkBaseImageDrift`; show committed-changes warning on image item when `SupportsCommit`; use `InspectContainer` to show stale image and bidirectional `Env Drift` items |
| `cmd/root.go` | In `Execute()`, suppress duplicate stderr printing when `errors.Is(err, ErrAborted)` while still exiting with status 1 |
| `cmd/clean.go` | Extract `confirmPromptFrom(io.Reader)` and package-level `promptReader` for deterministic prompt tests |
| `cmd/status_test.go` | Update `stubRuntime` with `ID()` and `InspectContainer`; add tests for stale container, bidirectional env drift, base drift, and committed-changes status |

*(Note: `cmd/commit.go` is intentionally unchanged — it must not update `p.Build.ImageDigests`.)*

---

## 7. Test Plan

1. **Unit tests — `internal/runtime/`**:
   - `apple_test.go`: `ID()`; `parseImageDigest` (CLI 1.7.1 `configuration.descriptor.digest`, legacy `index.digest`, `id` fallback with/without `sha256:`, empty array -> `ErrImageNotFound`, missing digest); `isNotFoundOutput` for CLI 1.7.1 `Error: container not found: <name>` and `image not found` stderr text; `parseAppleContainerInspect` (running object & legacy string, stopped, empty array -> `Exists: false`, image digest, env with `=` in values, labels); `buildRunArgs` with `Remove: true/false` and sorted `Labels`.
   - `docker_test.go`: `ID()`; `isDockerNotFound` for `No such container` / `No such object` / `No such image` vs daemon error; `parseDockerContainerInspect` (running/stopped, image digest, env list, null env, labels); `buildRunArgs` with `Remove: true/false` and sorted `Labels`; `parseEnvList` edge cases.
2. **Unit tests — `internal/profile/` & `internal/docker/`**:
   - `ImageDigests` & `BaseDigests` YAML round-trip (`omitempty` when empty, multi-runtime entries preserved); `SetBaseDigest` clears legacy `BaseDigest`; missing runtime key returns `""`.
   - `EphemeralContainerName` format, `glovebox-` prefix, and non-collision with `ContainerName`.
3. **Unit tests — `cmd/` (using configurable `stubRuntime`)**:
   - **Commit-overwrite protection (`cmd/build_test.go`)**:
     - Matching `ImageDigests[rtID]` -> builds without prompt, updates `ImageDigests[rtID]`.
     - Divergent `ImageDigests[rtID]`, user answers `n`, empty, or `io.EOF` -> returns `ErrAborted` (non-zero exit), does not write Dockerfile, call `BuildImage`, or save profile.
     - Divergent `ImageDigests[rtID]`, user answers `y` -> rebuilds and updates `ImageDigests[rtID]`.
     - Divergent `ImageDigests[rtID]`, `--force` -> rebuilds without prompt.
     - Warning wording: mentions `glovebox commit` and custom-mod steps when `SupportsCommit == true`; uses neutral wording when `SupportsCommit == false`.
     - Cross-runtime scenario: profile built on `docker` (has `ImageDigests["docker"]`, no `"apple"` entry), then `build` / `run` / `status` on `apple` -> zero false warnings; building on `apple` records `ImageDigests["apple"]` while preserving `ImageDigests["docker"]`.
     - `--generate-only` -> never prompts and preserves existing `ImageDigests` and `BaseDigests`.
     - `BuildImage` fails -> does not overwrite `ImageDigests`, `BaseDigests`, or `DockerfileDigest`.
   - **Profile, Dockerfile & container drift (`cmd/drift_test.go`, `cmd/status_test.go`)**:
     - Project profile drifted, global profile drifted, on-disk Dockerfile `fileModified` (distinct message from profile drift), `BaseDigests[rtID]` drifted, cross-runtime missing `BaseDigests[otherRT]` (no false warning), no drift.
     - `state.ImageDigest != currentImageDigest` -> `ImageStale == true` (both running and stopped in `gb status`).
     - Bidirectional env drift with `glovebox.passthrough_env` label: added key, removed key (removed from profile or unset on host), changed key value, empty label (`""`) with newly added host var; verify env values are never present in formatted output.
     - Legacy container without `glovebox.passthrough_env` label: detects added and changed host-set vars without false positives on image-defined env vars.
     - `gb status` shows committed-changes note on image item only when `SupportsCommit == true` and `currentDigest != ImageDigests[rtID]`.
   - **`gb run --fresh`, `-y`/`--yes`, & `--rm` (`cmd/run_test.go`)**:
     - `--fresh` + `--rm` together -> error.
     - `--fresh` on running container -> error, does not call `RemoveContainer`.
     - `--fresh` on stopped container with meaningful diff (`SupportsDiff: true`): declining (`n`, empty, or `io.EOF`) returns `ErrAborted` without removing; answering `y` removes and calls `RunInteractive` with `glovebox.passthrough_env` label; `-y`/`--yes` removes without prompting.
     - `--fresh` on stopped container with noise-only diff (`SupportsDiff: true`): removes without prompt and calls `RunInteractive`.
     - `--fresh` on stopped container when `SupportsDiff: false` (Apple Containers): prompts because cleanliness cannot be proven; declining (`n`, empty, or `io.EOF`) returns `ErrAborted` without removing; answering `y` removes and recreates; `-y`/`--yes` removes without prompting.
     - `--fresh` when no container exists -> no prompt, creates container directly.
     - `--rm` while persistent container exists/stopped: does not touch persistent container, calls `RunInteractive` with `Remove: true`, `-ephemeral-<pid>` name, and does not call `Diff`.
4. **Live smoke tests on BOTH Docker and Apple Containers (1.7.1)**:
   - Verify `GetImageDigest` and `InspectContainer` (matching image digest, parsed env, and `glovebox.passthrough_env` label) on both Docker and Apple Containers.
   - Verify cross-runtime workflow: build on one runtime, run `glovebox status` / `glovebox run` on the other -> no false drift or overwrite warnings.
   - Verify `glovebox run` in a temp project with no container yet on both runtimes (specifically exercising Apple CLI 1.7.1's `Error: container not found` path).
   - Verify live `glovebox run --fresh` (interactive prompt and `-y`/`--yes`) and `glovebox run --rm` (confirming `--rm` leaves the persistent container untouched and auto-removes the ephemeral container on exit) on **both** Docker and Apple Containers.
