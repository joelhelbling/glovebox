# Getting Started

This guide covers installation options and getting your first Glovebox environment running.

## Prerequisites

- A container runtime: [Apple Containers](https://github.com/apple/container) (macOS 26+ on Apple Silicon) or Docker
- Go 1.25+ (only if building from source)

## Installation

### Homebrew (macOS/Linux)

```bash
brew tap joelhelbling/glovebox
brew install glovebox
```

This installs the `glovebox` command and a `gb` shorthand alias.

### From Source

```bash
git clone https://github.com/joelhelbling/glovebox.git
cd glovebox
make build
```

Then add the `bin` directory to your PATH, or install system-wide:

```bash
make install  # installs to /usr/local/bin with gb symlink
```

## First Run

### Quick Start (Presets or Direct `run`)

If you want to get started right away with a curated setup, use a preset:

```bash
glovebox init --base --preset standard            # Ubuntu + zsh + neovim + mise
# Or try:
glovebox init --base --preset minimal             # Ubuntu + bash + vim
glovebox init --base --preset ai --os alpine      # Alpine + zsh + neovim + mise + claude-code
```

You can also customize non-interactively with `--mods` and `--yes` (`-y`) to overwrite an existing profile without prompting:

```bash
glovebox init --base --preset ai --mods tmux --yes
```

Or simply run `glovebox run` in any project directory — if no base profile exists yet, Glovebox offers to run `glovebox init --base` and build `glovebox:base` for you automatically.

### 1. Create Your Base Environment (Interactive)

To walk through all options interactively, run:

```bash
glovebox init --base
```

You'll be prompted to select:
- **Base OS**: Ubuntu, Fedora, or Alpine
- **Shell**: bash, zsh, or fish
- **Editor**: vim, neovim, helix, or emacs
- **Tools**: mise (runtime manager), tmux, homebrew, etc.
- **AI assistants**: claude-code, gemini-cli, opencode

Your selections are saved to `~/.glovebox/profile.yaml`.

### 2. Build the Base Image

```bash
glovebox build --base
```

This generates a Dockerfile and builds your `glovebox:base` image. This step takes a few minutes the first time, but you only need to do it once (or when you change your base profile).

### 3. Run Glovebox

Navigate to any project directory and start a sandboxed session:

```bash
cd ~/projects/my-app
glovebox run
```

If you haven't created a base profile yet, `glovebox run` will prompt to run `glovebox init --base` and build the base image before starting the container.

You're now inside a container with your project mounted at `/my-app`. Your shell, editor, and tools are all available.

### 4. Exit and Clean Up

When you're done, just exit the shell:

```bash
exit
```

Glovebox displays a summary of any filesystem changes and suggests running `glovebox commit` to persist them to the image or `glovebox reset` to discard them. See [Architecture](architecture.md) for details on container persistence.

To remove all Glovebox containers and images:

```bash
glovebox clean --all
```

## Next Steps

- [Commands Reference](commands.md) - Full command documentation
- [Composable Mods](mods.md) - Available mods and how they work
- [Workflows](workflows.md) - Common usage patterns
- [Custom Mods](custom-mods.md) - Create your own mods
