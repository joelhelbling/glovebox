# Commands Reference

Glovebox provides a `gb` shorthand alias for all commands. Both `glovebox <command>` and `gb <command>` work identically.

## Quick Reference

| Command | Description |
|---------|-------------|
| `glovebox init --base` | Create base profile |
| `glovebox init` | Create project profile |
| `glovebox build --base` | Build base image |
| `glovebox build` | Build project image |
| `glovebox run` | Start sandboxed session |
| `glovebox status` | Show current state |
| `glovebox list` | List all glovebox containers and images (aliases: `ls`, `ps`) |
| `glovebox stop [dir]` | Stop running glovebox container(s) (`--all` to stop all) |
| `glovebox add <mod>...` | Add one or more mods to profile |
| `glovebox remove <mod>...` | Remove one or more mods from profile |
| `glovebox commit` | Persist container changes to image |
| `glovebox reset` | Discard container changes |
| `glovebox diff` | Show changes in container filesystem |
| `glovebox clean` | Remove project container/image |
| `glovebox clone <repo>` | Clone and start glovebox |
| `glovebox mod list` | List available mods |

## Initialization

### `glovebox init --base`

Creates your base profile at `~/.glovebox/profile.yaml`. Without flags, launches an interactive wizard to select:

- Base OS (Ubuntu, Fedora, or Alpine)
- Shell (bash, zsh, fish)
- Editor (vim, neovim, helix, emacs)
- Tools (mise, tmux, homebrew)
- AI assistants (claude-code, gemini-cli, opencode)

Only mods compatible with your selected OS are shown.

#### Non-Interactive & Preset Flags

Skip the interactive wizard by combining any of these flags:

- `--preset <minimal|standard|ai>` — Start from a curated set of mods:
  - `minimal`: `shells/bash`, `editors/vim`
  - `standard`: `shells/zsh`, `editors/neovim`, `tools/mise`
  - `ai`: `shells/zsh`, `editors/neovim`, `tools/mise`, `ai/claude-code`
- `--os <ubuntu|fedora|alpine>` — Choose the base OS (only valid with `--base`; defaults to `ubuntu` in non-interactive mode).
- `--mods <mod1,mod2,...>` — Specify mods explicitly (comma-separated or repeatable). When combined with `--preset`, `--mods` appends to the preset's mods (rather than replacing them); OS variants are resolved automatically and duplicates are removed.
- `--yes` / `-y` — Accept defaults (`standard` preset on `--base` if neither `--preset` nor `--mods` is given), overwrite an existing profile without prompting, and skip the post-init menu.

When any of `--preset`, `--mods`, or `--yes` is passed, `glovebox init` runs completely non-interactively (printing non-blocking hints for any `suggested_env` variables and showing next steps instead of the post-init menu).

```bash
glovebox init --base --preset minimal                  # Ubuntu + bash + vim
glovebox init --base --preset standard                 # Ubuntu + zsh + neovim + mise
glovebox init --base --preset ai --os alpine           # Alpine + zsh + neovim + mise + claude-code-alpine
glovebox init --base --preset ai --mods tmux --yes     # Appends tmux to the ai preset, overwrites without prompt
glovebox init --base --yes                             # Default Ubuntu + standard preset, non-interactive
```

### `glovebox init`

Creates a project-specific profile at `.glovebox/profile.yaml` in the current directory. Use this when a project needs tools beyond your base image.

In interactive mode, mods already installed in your base profile are annotated with `(already in base)`. You can also create project profiles non-interactively with `--preset` and/or `--mods` (the OS is inherited from your base profile; preset mods already in `~/.glovebox/profile.yaml` are automatically skipped, and `--mods` appends additional project mods):

```bash
glovebox init --mods languages/python,tmux
glovebox init --preset ai --mods languages/nodejs --yes
```

## Building

### `glovebox build --base`

Builds the `glovebox:base` image from your global profile (`~/.glovebox/profile.yaml`). This is your standard development environment used across all projects.

### `glovebox build`

Builds a project-specific image that extends `glovebox:base`. If no project profile exists, falls back to building/rebuilding the base image.

The project image is tagged as `glovebox:<dirname>-<hash>` where the hash is derived from the project path.

### `glovebox build --generate-only`

Generates the Dockerfile without building the image. Useful for debugging or customization.

## Running

### `glovebox run [directory]`

Starts a Glovebox session. If no directory is specified, uses the current directory.

Flags:
- `-e, --env NAME=VALUE` (repeatable) — Inject or override an environment variable for a new container (highest precedence over `.glovebox/env`, `~/.glovebox/env`, and `passthrough_env`). On an existing container, reports that `--fresh` is required so the flag is never silently ignored. Because `-e` values appear on `glovebox`'s own command line (visible in `ps` and shell history), prefer `~/.glovebox/env` or `.glovebox/env` for private secrets.
- `--fresh` — Recreate the project's persistent container from the current image (`-y`/`--yes` to skip confirmation).
- `--rm` — Run an ephemeral container removed on exit.

Behavior:
- **No base profile yet**: Prompts to run `glovebox init --base` right away, then automatically builds `glovebox:base` if needed and starts your session
- **First run**: Creates a new container from the appropriate image and injects secrets from `~/.glovebox/env`, `.glovebox/env`, `passthrough_env`, and `-e` flags
- **Subsequent runs**: Starts the existing container, preserving any changes
- **On exit**: Shows a summary of filesystem changes (if any)

The project directory is mounted at `/<project-name>` inside the container.

#### Running a command instead of a shell

Everything after `--` is a command to run inside the container instead of opening an
interactive session:

```bash
glovebox run -- claude -c "Do the thing"
glovebox run --fresh -y -- make test
glovebox run ~/projects/my-app -- ls -la
glovebox run --rm -- pip install requests
```

- The command is handed to the container as an argument list. Glovebox never re-parses it, so
  options after `--` belong to the command (`--fresh` after `--` is the command's flag, not
  glovebox's). At most one directory may appear before `--`; more than one is an error.
- The command's exit status becomes glovebox's exit status, so it works in scripts and CI: a
  command that exits `125` exits `125`. (`125` is also the container CLI's own failure code, so on
  the paths where the command *is* the container's init process - `--rm`, and a new container on
  Apple Containers - the two cannot be told apart.) When it is glovebox's own tooling that fails
  instead (missing image, container name already in use, daemon problems), you get a plain error
  and exit `1`.
- The command runs in the project's existing container when there is one, so tools you
  installed earlier are still there. On Docker a new container is created and started detached
  (created with a TTY so its shell init stays alive), so a later plain `glovebox run` still
  opens a shell in it.
- With `--rm`, the command is the ephemeral container's init process and the container is
  removed when it exits.
- In command mode glovebox's own commentary - the banner, profile and drift warnings, the
  "Session ended" change summary, and the log of an image that has to be built on the way (first
  run in a project, or after `glovebox clean`) - is written to stderr, so stdout carries only the
  command's output: `glovebox run -- cat file | wc -l` pipes exactly what the command printed.
  Diagnostics the container CLI itself writes to stdout (such as `docker exec`'s "not found in
  $PATH" message) arrive exactly as they would from `docker exec`.
- A pseudo-TTY is requested only when you are actually at a terminal, and only for command
  runs; a plain interactive `glovebox run` is unchanged.
- Interrupting glovebox with Ctrl-C (`SIGINT`/`SIGTERM`) while a one-shot command runs stops the
  container glovebox started for that command - including one interrupted while it is still
  starting - and the run exits `130` (`143` after `SIGTERM`) the way a shell reports an
  interrupted command. Two limits follow from glovebox only stopping containers it started: a
  container glovebox started for the command is stopped when the command finishes even if another
  session attached to it in the meantime (that session ends with the container), and when the
  container was already running glovebox leaves it running, so the interrupted command keeps
  running inside it.
- After the command finishes you get the same change summary as after an interactive session; run
  `glovebox commit` to keep what the command changed. `-y`/`--yes` also skips the `--fresh`
  confirmation.
- Glovebox never prompts while a command owns stdin, because a prompt would eat the command's own
  input: `--fresh` needs `-y`/`--yes`, a missing base profile is reported as "run `glovebox init
  --base` first", and a Dockerfile or image that would need a rebuild confirmation is reported as
  "run `glovebox build` first". At a terminal, the usual prompts appear as always.
- Apple Containers has no way to create a container without running it, and a stopped Apple
  container only stays alive while a session is attached. There, a command for a new container
  becomes that container's init process - run `glovebox run --fresh -- <command>` for a clean
  container, `--rm` for a throwaway one, or plain `glovebox run` afterwards to get a shell back.
  Glovebox reports this rather than silently failing when an existing stopped Apple container
  cannot host the command.

### `glovebox clone <repo>`

Clones a git repository and immediately starts a Glovebox session in it.

Repository can be:
- `user/repo` - GitHub shorthand (e.g., `rails/rails`)
- Full URL - GitHub, GitLab, Bitbucket, or any git URL

```bash
glovebox clone rails/rails
glovebox clone https://gitlab.com/user/repo.git
```

## Global Flags

### `--runtime <name>`

Override automatic container runtime detection (e.g., `apple` or `docker`). You can also set the `GLOVEBOX_RUNTIME` environment variable; `--runtime` takes precedence over `GLOVEBOX_RUNTIME`.

```bash
glovebox --runtime docker run
GLOVEBOX_RUNTIME=docker glovebox status
```

## Profile Management

### `glovebox add <mod>...`

Adds one or more mods to your profile. If a project profile exists (`.glovebox/profile.yaml`), adds to that; otherwise adds to the global profile. Use `--base` (`-b`) to always target the global base profile (`~/.glovebox/profile.yaml`).

You can pass full mod IDs, OS-agnostic base names, or bare mod names without the category prefix (when unambiguous):

```bash
glovebox add editors/vim         # Resolves to editors/vim-ubuntu on Ubuntu
glovebox add vim claude-code     # Bare names + multiple mods in one command
glovebox add --base zsh neovim   # Add directly to your global base profile
```

All arguments are validated before saving—if any mod is unknown, ambiguous, or incompatible with your profile's OS, no changes are written. If an added mod declares `suggested_env` variables (such as `ANTHROPIC_API_KEY` for `ai/claude-code`) that are not yet in `passthrough_env`, Glovebox prints a non-blocking hint.

### `glovebox remove <mod>...`

Removes one or more mods from your profile. Alias: `glovebox rm`

Like `add`, supports multiple mods, bare mod names, OS-specific resolution, and `--base` (`-b`) to target the global base profile:

```bash
glovebox remove editors/vim      # Removes editors/vim-ubuntu if installed
glovebox rm vim claude-code      # Remove multiple mods by bare name
glovebox rm --base zsh           # Remove from your global base profile
```

## Status and Information

### `glovebox status`

Shows the current state of your Glovebox environment:

- Profile locations and contents
- Image status (built, needs rebuild)
- Container status (exists, running, image/env/state drift)
- Persisted agent state paths and isolation mode (`shared` or `isolated`)
- Mods in use

### `glovebox list`

Lists all Glovebox containers (running and stopped) and Glovebox images managed by the active container runtime. Aliases: `glovebox ls`, `glovebox ps`.

```bash
glovebox list
glovebox ps
glovebox --runtime docker ls
```

## Container Management

### `glovebox stop [directory]`

Stops the running Glovebox container for the current directory (or the specified directory). Use `--all` (`-a`) to stop all running Glovebox containers across all projects.

```bash
glovebox stop                   # Stop container for current directory
glovebox stop ~/code/my-app     # Stop container for a specific project
glovebox stop --all             # Stop all running glovebox containers
```

### `glovebox commit`

Commits changes from the current project's container to its image. The container is removed and a fresh one will be created on the next `glovebox run`.

Use this after installing tools or making configuration changes you want to keep permanently.

### `glovebox reset`

Discards all changes in the current project's container. The container is removed and a fresh one will be created from the original image on the next `glovebox run`.

Use this when you want to return to a clean state.

### `glovebox diff`

Shows changes in the container's filesystem compared to the original image. Useful for seeing what's been modified before deciding whether to commit or reset.

## Cleanup

### `glovebox clean`

Removes the project container for the current directory. The image and persisted agent state are preserved, so committed changes and agent logins remain.

### `glovebox clean --image`

Removes both the project container and image. Any user-committed changes to the image will be lost. The base image and persisted agent state are preserved.

### `glovebox clean --all`

Removes all Glovebox containers and images, including the base image. Requires confirmation. Persisted agent state under `~/.glovebox/state/` is **preserved** unless you also pass `--include-state`.

### `glovebox clean --include-state`

- With `--all` (`glovebox clean --all --include-state`): also removes `~/.glovebox/state/` (all shared and per-project agent logins).
- Without `--all` (`glovebox clean --include-state`): also removes this project's isolated state directory (`~/.glovebox/state/projects/<container-name>`) if present, leaving shared state untouched.

## Mod Commands

### `glovebox mod list`

Lists all available mods organized by category. Alias: `glovebox mod ls`

```
$ glovebox mod list

  ┃ Available Mods
  ┃
  ┃ os/
  ┃   alpine       Alpine Linux base image (lightweight, musl-based)
  ┃   fedora       Fedora base image with core dependencies
  ┃   ubuntu       Ubuntu base image with core dependencies
  ┃
  ┃ shells/
  ┃   bash         Bash shell (default, minimal configuration)
  ┃   fish         Fish shell - the friendly interactive shell (for Alpine, Fedora, Ubuntu)
  ┃   zsh          Z shell with sensible defaults (for Alpine, Fedora, Ubuntu)
  ...
```

Mods marked with `(for Alpine, Fedora, Ubuntu)` have OS-specific variants. When you `add` or `remove` these mods, Glovebox automatically resolves to the correct variant for your profile's OS.

### `glovebox mod cat <id>`

Outputs a mod's raw YAML to stdout. Supports full mod IDs, OS-agnostic base names, and unambiguous bare names (e.g., `vim`, `claude-code`). Useful for understanding what a mod does or as a starting point for custom mods.

```bash
glovebox mod cat vim
glovebox mod cat editors/neovim > ~/.glovebox/mods/editors/neovim.yaml
```

### `glovebox mod create <name>`

Creates a new custom mod from a template. The mod is created in your project's `.glovebox/mods/` directory (or `~/.glovebox/mods/` with `--global`).

```bash
glovebox mod create my-tool          # Creates .glovebox/mods/custom/my-tool.yaml
glovebox mod create tools/my-tool    # Creates .glovebox/mods/tools/my-tool.yaml
glovebox mod create my-tool --global # Creates ~/.glovebox/mods/custom/my-tool.yaml
```
