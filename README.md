# gumcp

A beautiful, resumable `cp` replacement built with [Charm](https://charm.sh)'s
[`gum`](https://github.com/charmbracelet/gum), [Bubble Tea](https://github.com/charmbracelet/bubbletea)
and [Bubbles](https://github.com/charmbracelet/bubbles).

`gumcp` mirrors the everyday `cp` interface, draws a gum-styled gradient
progress screen while copying, and can resume interrupted copies where they
left off.

## Features

- **Gum-styled TUI** — rounded pink border, gum color palette and a smooth
  purple-to-pink gradient progress bar via `charmbracelet/bubbles/progress`.
- **Per-file and overall progress** — percentage, bytes copied, speed and ETA
  for the current file, plus an overall bar for multi-file copies.
- **Resumable copies** — interrupted files continue from the destination's
  current size on the next run. Copy state is validated against the source
  path, size and modification time so unrelated files are never appended to.
- **cp-compatible options** — `-r/-R`, `-L`, `-P`, `-a`, `-d`, `-p`, `-n`,
  `-f`, `-v`, `-t DIR`, `-T`, `--` and clustered short flags such as `-rfv`.
- **Safe fallback** — when stderr is not a terminal (or `--no-progress` is
  passed), `gumcp` runs silently with the same copy and resume behavior.
- **Cross-platform** — builds and runs on Linux, macOS and Windows.

## Usage

```bash
gumcp [OPTIONS] SOURCE... DEST
gumcp [OPTIONS] -t DIRECTORY SOURCE...
```

Examples:

```bash
# Copy a file with the progress screen
gumcp backup.tar.zst /mnt/backups/

# Recursively copy a directory, preserving metadata
gumcp -a ~/projects /mnt/backups/projects

# Copy several files into a directory
gumcp -t /mnt/backups a.tar zst.md photo.jpg

# Replace cp in your shell
alias cp='gumcp'
```

### Resuming

Press `Ctrl+C` while a copy is running (or send `SIGINT`/`SIGTERM`) to pause.
The destination file and a small resume state file are left in place. Running
the exact same command again resumes each incomplete file from its destination
size:

```text
gumcp -a ~/projects /mnt/backups/projects
# interrupted ...
gumcp -a ~/projects /mnt/backups/projects   # continues where it stopped
```

State files are stored in:

- Linux/macOS: `$XDG_STATE_HOME/gumcp` or `~/.local/state/gumcp`
- Windows: `%LocalAppData%\gumcp`

Each state file records the source path, destination path, source size and
modification time. It is removed after a file finishes successfully. Pass
`--no-resume` to disable resuming and force a fresh copy, or `--state-dir DIR`
to choose where state files live.

### Options

```text
-r, -R, --recursive          copy directories recursively
-L, --dereference            always follow symbolic links in SOURCE
-P, --no-dereference         never follow symbolic links in SOURCE
-a, --archive                same as -dR --preserve
-d                           same as --no-dereference --preserve
-p, --preserve               preserve mode and modification time
-n, --no-clobber             do not overwrite an existing file
-f, --force                  accepted for cp compatibility
-v, --verbose                print copied paths
-t, --target-directory DIR   copy all SOURCE arguments into DIR
-T, --no-target-directory    treat DEST as a normal file
    --no-progress            disable the interactive progress bar
    --no-resume              do not resume interrupted copies; start over
    --resume                 resume interrupted copies (default)
    --state-dir DIR          directory for resume metadata
-h, --help                   show help
-V, --version                show version
```

## Build from source

```bash
go build -o gumcp .
go test ./...
```

Or with Nix:

```bash
nix build .#default
./result/bin/gumcp --version
```

## NixOS / Home Manager

The repository is a Nix flake exposing `packages.<system>.default`,
`packages.<system>.gumcp`, `apps.<system>.default`, and `overlays.default`.

Add it to your NixOS configuration:

```nix
# flake.nix
{
  inputs = {
    gumcp = {
      url = "github:Marin-Kitagawa/gumcp";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };
}
```

Then install it either directly or through the overlay:

```nix
# configuration.nix (with an overlay)
nixpkgs.overlays = [
  inputs.gumcp.overlays.default
];

environment.systemPackages = with pkgs; [
  gumcp
];
```

Or without an overlay:

```nix
environment.systemPackages = [
  inputs.gumcp.packages.${pkgs.stdenv.hostPlatform.system}.default
];
```

For Home Manager:

```nix
home.packages = [
  inputs.gumcp.packages.${pkgs.stdenv.hostPlatform.system}.default
];

programs.zsh.shellAliases.cp = "gumcp";
```

The Nix package version is read from the `VERSION` file in this repository, and
Go dependencies are vendored in `vendor/` so no `vendorHash` has to be updated
by hand.

If you manage packages with [`niv`](https://github.com/nmattia/niv), you can
track the source tarball in `nix/sources.json` instead of a flake input:

```bash
niv add Marin-Kitagawa/gumcp --name gumcp
niv update gumcp   # update to the latest commit later
```

The NixOS configuration in `~/github/nixos-config` uses this niv-managed flow
through its `pkgs/terminals/gumcp.nix` expression:

```nix
let
  sources = import ../nix/sources.nix;
  src = sources.gumcp.outPath;
  version = lib.strings.trim (builtins.readFile (src + "/VERSION"));
in
# configuration.nix overlay
gumcp = super.callPackage ./pkgs/terminals/gumcp.nix {};
```

## CI / Releases

Three GitHub Actions workflows build native artifacts per operating system:

- `.github/workflows/build-linux.yml` — Linux `amd64` and `arm64` tarballs
- `.github/workflows/build-macos.yml` — macOS `amd64` and `arm64` tarballs (cross-compiled with `CGO_ENABLED=0`)
- `.github/workflows/build-windows.yml` — Windows `amd64` and `arm64` zip archives

Each workflow runs the test suite, cross-compiles with `CGO_ENABLED=0`, injects
the git tag/ref as `main.version`, and uploads the packaged binary as a
workflow artifact. On version tags such as `v0.1.0`, all three workflows also
publish their archives to the GitHub Release for that tag, so the binaries
appear under the repository's Releases section.

```bash
git tag v0.1.0
git push origin v0.1.0
```

## License

MIT
