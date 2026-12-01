# Configuration

Glovebox configuration lives in YAML profile files and supports environment variable passthrough.

## Profile Files

### Global Profile

**Location:** `~/.glovebox/profile.yaml`

Defines your base development environment used across all projects.

```yaml
version: 1
mods:
  - os/ubuntu
  - shells/zsh-ubuntu
  - editors/neovim
  - tools/mise
  - tools/homebrew
  - ai/claude-code
passthrough_env:
  - ANTHROPIC_API_KEY
  - GITHUB_TOKEN
```

Create with: `glovebox init --base`

### Project Profile

**Location:** `.glovebox/profile.yaml` (in project directory)

Defines project-specific extensions to the base image.

```yaml
version: 1
mods:
  - languages/nodejs
  - tools/tmux
passthrough_env:
  - DATABASE_URL
```

Create with: `glovebox init`

## Profile Fields

| Field | Description |
|-------|-------------|
| `version` | Profile format version (currently `1`) |
| `mods` | List of mod IDs to include |
| `passthrough_env` | Environment variables to pass from host |
| `isolate_state` | When `true`, isolate persisted agent state directories per project instead of sharing across projects (default: `false`) |

## Secrets & Environment Variables

Glovebox injects secrets and environment variables into containers from four sources, in order of precedence (most specific wins):

1. `glovebox run -e NAME=VALUE` (repeatable) — one-off override for a single container creation
2. `<project>/.glovebox/env` — project-scoped secrets
3. `~/.glovebox/env` — shared secrets available to all projects
4. `passthrough_env` in `profile.yaml` — variables copied from the host shell environment

### Env Files (`~/.glovebox/env` and `.glovebox/env`)

Env files are the preferred way to provide API keys (such as `ANTHROPIC_API_KEY`, `OPENROUTER_API_KEY`, or `OPENAI_API_KEY`) without exporting them into every process on your host.

**Format:** Plain `KEY=VALUE` lines (optional leading `export ` prefix and UTF-8 BOM accepted), full `#` comment lines, and blank lines ignored. Optional matching surrounding single or double quotes are stripped from values; unterminated opening quotes (multi-line values) and trailing text after a closing quote (such as `KEY="value" # note`) are rejected. No variable interpolation, command substitution, or inline `#` stripping is performed—`#` inside an unquoted value is kept literal so secrets containing `#` are never truncated. Unquoted values cannot be empty or consist only of `=` (so a bare base64 token pasted without a `KEY=` prefix is never mistaken for a variable name); write `KEY=""` for an intentional empty value (which overrides lower-precedence sources including host `passthrough_env`) and `KEY="="` for a literal `=`. Values in env files and `-e` must be valid UTF-8, single-line (no newlines; on Apple Containers Unicode line-break characters are also rejected), and each `KEY=VALUE` entry must be under 64 KiB (Docker's `--env-file` line limit). Host `passthrough_env` variables continue to be inherited directly from the host environment and support multi-line values (such as PEM keys or JSON blobs). Reserved internal variables (`MISE_TRUSTED_CONFIG_PATHS`) cannot be overridden.

```bash
# ~/.glovebox/env (chmod 600)
ANTHROPIC_API_KEY=sk-ant-...
OPENROUTER_API_KEY="sk-or-..."
```

Because env files take precedence over `passthrough_env`, a project-scoped key in `.glovebox/env` will not be silently overridden by a broader key exported in your host shell.

### One-Off Overrides (`glovebox run -e`)

Pass `-e NAME=VALUE` (repeatable) to `glovebox run` to override a variable for a new container (`run` with no container, `run --fresh`, or `run --rm`):

```bash
glovebox run --fresh -e OPENROUTER_API_KEY=sk-or-temp
```

Container environment variables are fixed at container creation. If a container already exists, `glovebox run -e ...` reports that the container must be recreated with `--fresh` rather than silently ignoring the flag.

> **Privacy note:** Values passed with `-e NAME=VALUE` appear on `glovebox`'s own command line (visible to local users via `ps`) and are typically saved in your shell history. Use `~/.glovebox/env` or `.glovebox/env` when keeping secret values private on the host matters.

### Safety & Security Notes

- **Values are never printed or exposed to the container CLI environment:** Startup banners, `glovebox status`, drift warnings, container labels, and error messages only ever show variable names and their source (`project file`, `global file`, `host`, or `-e flag`). Variables from env files and `-e` are delivered to both Docker and Apple Containers over an in-memory pipe (`--env-file /dev/fd/3`), keeping values off disk, out of runtime CLI arguments, and out of the host `docker`/`container` client's own process environment. Host `passthrough_env` variables are passed by name only (`-e NAME`) so the container runtime inherits them directly from your unmodified host environment.
- **File permissions:** Restrict env files with `chmod 600 ~/.glovebox/env` and `chmod 600 .glovebox/env`. Glovebox warns if either file is readable by group or others.
- **Git safety:** `.glovebox/env` lives next to `.glovebox/profile.yaml`, which is normally committed. Keep `.glovebox/env` in `.gitignore` (`glovebox init` adds it automatically in git repositories). Glovebox warns on `run` and `status` if `.glovebox/env` is tracked by git or not ignored.
- **Mount visibility:** Your project directory is mounted into the container at `/<project-name>`, so `<project>/.glovebox/env` is readable inside the container filesystem as well as via its injected environment variables. Only put secrets in `.glovebox/env` that you intend that project's container to have access to.
- **Environment drift:** Glovebox records injected variable names (never values) on the container and warns if keys are added, removed, or changed in your env files or host environment so you know when to run `glovebox run --fresh`. Variables overridden with `-e` are exempted from drift warnings by variable name so one-off overrides do not cause permanent drift notices (editing a same-named key in an env file will therefore not trigger a drift warning for that variable until the container is recreated).

## Environment Variable Passthrough

`passthrough_env` in `profile.yaml` continues to work unchanged for copying variables already exported in your host shell:

### Configuration

Add variables to `passthrough_env` in your profile:

```yaml
passthrough_env:
  - ANTHROPIC_API_KEY
  - OPENAI_API_KEY
  - GITHUB_TOKEN
  - AWS_ACCESS_KEY_ID
  - AWS_SECRET_ACCESS_KEY
```

### Behavior

- Variables from both global and project profiles are merged
- Only variables that are set in your host environment are passed through
- If a variable isn't set on the host, it's silently skipped
- Variables defined in `~/.glovebox/env`, `.glovebox/env`, or `-e` override the host value

### Visibility

When entering a container, Glovebox shows the active runtime and which variables are being injected (by name and source only):

```
  ┃ glovebox
  ┃
  ┃ Workspace   ~/projects/my-app
  ┃ OS          ubuntu
  ┃ Runtime     Apple Containers
  ┃ Image       glovebox:my-app-abc1234
  ┃ Container   glovebox-my-app-abc1234 (new)
  ┃ Env         ANTHROPIC_API_KEY (global file), GITHUB_TOKEN (host)
```

`glovebox status` lists configured secrets by name and source alongside `passthrough_env` variables.

### Security Note

Injected environment variables (from env files, `-e`, or `passthrough_env`) are visible inside the container. Anyone (or any code) with access to the container can read them. This is intentional—they're needed for tools to work—but be aware of what you're exposing.

## Persisted Agent State

AI coding assistant mods can declare `persist:` directories (such as `~/.claude`, `~/.gemini`, or `~/.local/share/opencode`) so logins and agent state survive container resets, `run --fresh`, `run --rm`, and image rebuilds.

### How It Works

- **Shared by default:** Each declared directory is backed by a host directory under `~/.glovebox/state/shared/<mod-name>/<path>` (with `~/.glovebox/state` and all parent directories created owner-only at `0700` without following symlinks) and bind-mounted into the container at `/home/dev/<path>`. Log in once in any container and every later container is already logged in.
- **Per-project and global isolation:** Set `isolate_state: true` in `.glovebox/profile.yaml` to scope a single project's mounts under `~/.glovebox/state/projects/<container-name>/<mod-name>/<path>` instead of `~/.glovebox/state/shared/`, or set `isolate_state: true` in your **global** `~/.glovebox/profile.yaml` to force per-project isolation for **every** project:

  ```yaml
  version: 1
  isolate_state: true
  mods:
    - ai/claude-code
  ```

- **Rebuilding existing images:** `ai/claude-code` sets `CLAUDE_CONFIG_DIR=/home/dev/.claude` inside the image, and image builds pre-create persisted mountpoints as the `dev` user. If you built images before this feature existed, run `glovebox build --base` (and `glovebox build` for project images) followed by `glovebox run --fresh` so `CLAUDE_CONFIG_DIR` and `dev`-owned mountpoints take effect.
- **Visibility and cleanup:** `glovebox status` lists persisted paths and whether they are `shared` or `isolated`, and warns (alongside `glovebox run`) if an existing container's mounts do not reflect current mod declarations or `isolate_state` changes (recreate with `glovebox run --fresh` or `glovebox reset`). `glovebox clean --all` preserves `~/.glovebox/state/` unless `--include-state` is explicitly passed.
- **Directories only:** `persist:` entries must be directories inside the container user's home directory (`~/...` or `/home/dev/...`) and must not overlap or nest, contain `..`, `:`, or `,`, or point to symlinks. Agents commonly update credentials via atomic write-then-rename, which fails on single-file bind mounts.
- **Permissions and UID ownership:** `~/.glovebox/state` and all intermediate parent directories are always kept `0700` (owner-only on the host). On Linux Docker when your host UID matches container `dev` UID `1000`, the mounted leaf directory is also `0700`. On Apple Containers (where VirtioFS exposes host files without `uidmap`) and on Linux Docker when your host UID is not `1000`, the mounted leaf directory uses `0777` inside the `0700` parent tree so `dev` (UID `1000`) can write. On Linux Docker with host UID != `1000`, files created inside the container will be owned by UID `1000` on the host and may require `sudo` to read or remove (Glovebox prints a warning on container creation and `glovebox clean --include-state` reports any remaining paths).
- **Never mounts host agent directories:** Glovebox **never** mounts your host's real `~/.claude`, `~/.codex`, `~/.gemini`, etc. On macOS some agents keep credentials in the Keychain anyway, and those host directories contain settings, hooks, and MCP configurations that host agents execute—mounting them read-write would let sandboxed code execute on the host.

### Security Notes

- **Sandbox read/write access:** Anything mounted into a container is readable and writable by everything that runs inside the sandbox.
- **Shared state blast radius and untrusted projects:** With shared state (the default), a login is available to every project's container, and one container can modify agent settings or state that other containers load. Because `.glovebox/profile.yaml` lives inside the writable workspace mount, code inside an untrusted container could edit `.glovebox/profile.yaml` to flip `isolate_state` back to `false` for future `--fresh`/`--rm` runs. To enforce isolation against untrusted projects, set `isolate_state: true` in your **global** `~/.glovebox/profile.yaml` (which is not mounted into the container)—global `isolate_state: true` overrides any project profile setting.
- **Scope of exposure:** Persisting state does not change what a container can reach once you have logged in inside it; it changes how widely one login is shared across containers.

## Runtime Selection (`GLOVEBOX_RUNTIME`)

By default, Glovebox auto-detects the container runtime (preferring Apple Containers on macOS and falling back to Docker). You can override this with:

- The `--runtime <name>` flag (e.g., `--runtime docker` or `--runtime apple`)
- The `GLOVEBOX_RUNTIME` environment variable (e.g., `export GLOVEBOX_RUNTIME=docker`)

The `--runtime` flag takes precedence over `GLOVEBOX_RUNTIME`.

## File Locations

### Global (User) Files

| Path | Purpose |
|------|---------|
| `~/.glovebox/profile.yaml` | Global profile (base image definition) |
| `~/.glovebox/env` | Shared secrets (`KEY=VALUE`, `chmod 600`) |
| `~/.glovebox/Dockerfile` | Generated base Dockerfile |
| `~/.glovebox/mods/` | Custom global mods |
| `~/.glovebox/state/` | Persisted agent state directories (shared and per-project isolated, `0700`) |

### Project Files

| Path | Purpose |
|------|---------|
| `.glovebox/profile.yaml` | Project profile (extends base) |
| `.glovebox/env` | Project-scoped secrets (`KEY=VALUE`, `chmod 600`, keep in `.gitignore`) |
| `.glovebox/Dockerfile` | Generated project Dockerfile |
| `.glovebox/mods/` | Custom project mods |

### Generated Dockerfiles

The `Dockerfile` in each location is generated by `glovebox build`. You can inspect it to understand what's being built, but don't edit it directly—changes will be overwritten.

To customize the build, modify your profile or create custom mods.

## Image and Container Naming

### Images

| Type | Tag |
|------|-----|
| Base | `glovebox:base` |
| Project | `glovebox:<dirname>-<hash>` |

The hash is derived from the absolute path to ensure uniqueness across projects with the same name.

### Containers

| Type | Name |
|------|------|
| Base (rare) | `glovebox-base` |
| Project | `glovebox-<dirname>-<hash>` |

## Example Configurations

### Minimal Base Profile

```yaml
version: 1
mods:
  - os/ubuntu
  - shells/bash
  - editors/vim
```

### Full-Featured Base Profile

```yaml
version: 1
mods:
  - os/ubuntu
  - shells/zsh-ubuntu
  - editors/neovim
  - tools/mise
  - tools/homebrew
  - tools/tmux
  - ai/claude-code
passthrough_env:
  - ANTHROPIC_API_KEY
  - OPENAI_API_KEY
  - GITHUB_TOKEN
  - GH_TOKEN
```

### Python Project Profile

```yaml
version: 1
mods:
  - languages/python
passthrough_env:
  - VIRTUAL_ENV
  - PYTHONPATH
```

### Node.js Project Profile

```yaml
version: 1
mods:
  - languages/nodejs
passthrough_env:
  - NODE_ENV
  - NPM_TOKEN
```
