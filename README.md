# tracktrim

`tracktrim` is a terminal utility for removing unwanted audio and subtitle tracks from media files without re-encoding.

It recursively scans a directory, groups files with identical audio/subtitle track sets, and opens an interactive TUI with color-coded sections where you choose which tracks to keep for each group. It then remuxes only the changed files with `ffmpeg -c copy`. Video, audio, and subtitle streams keep their original encoded data; no GPU or software transcoding is involved.

## Requirements

- `ffmpeg` and `ffprobe` available in `PATH`.
- Go 1.24 or newer only when building from source.

## Installing ffmpeg and ffprobe

`ffmpeg` and `ffprobe` ship in the same FFmpeg package.

**macOS**

```sh
brew install ffmpeg
```

**Debian/Ubuntu**

```sh
sudo apt update && sudo apt install ffmpeg
```

**Fedora/RHEL**

```sh
sudo dnf install ffmpeg
```

If the package is unavailable, enable RPM Fusion first.

**Arch Linux**

```sh
sudo pacman -S ffmpeg
```

**Windows**

```sh
winget install --id Gyan.FFmpeg -e
```

Or with Chocolatey or Scoop:

```sh
choco install ffmpeg
scoop install ffmpeg
```

**Manual fallback (any OS)**

Download from <https://ffmpeg.org/download.html> and add its `bin` directory to `PATH`.

**Verify**

```sh
ffmpeg -version
ffprobe -version
```

## Installation

Download a prebuilt archive for your OS/architecture from the repository's **Releases** page, unpack it, and put `tracktrim` in your `PATH`.

Or build from source:

```sh
go build -trimpath -o tracktrim ./cmd/tracktrim
```

The resulting binary is self-contained; only `ffmpeg` and `ffprobe` are needed at runtime.

## Usage

```text
tracktrim [--depth N] [PATH]
```

| Argument | Description |
|---|---|
| `--depth N` | Directory depth to scan (default `1`). `0` scans only the root directory; `1` also scans immediate subdirectories; larger values recurse further. Must be `>= 0`. |
| `PATH` | Root directory to scan (default `.`). Symlinks are resolved before scanning. |
| `-h`, `--help` | Print usage and exit with code `0`. |

Flags must appear before `PATH`.

Supported media extensions (case-insensitive): `.mkv`, `.mp4`, `.m4v`, `.mov`, `.webm`, `.avi`, `.ts`, `.m2ts`, `.mts`, `.mpg`, `.mpeg`, `.flv`, `.wmv`, `.ogv`, `.3gp`.

A file is considered a media file only if `ffprobe` reports at least one video stream.

## Interactive flow

1. **Scan** the selected directory up to the requested depth. A progress bar shows scan progress.
2. **Pick tracks per group**, one screen per group titled `Group 1`, `Group 2`, ... Files with the same ordered audio and subtitle tracks share a group. Each screen shows `Audio` (cyan) and `Subtitles` (magenta) sections:
   - `↑`/`↓` or `k`/`j` move between tracks;
   - `Space` marks one or more tracks to keep;
   - `Enter` confirms the group;
   - unchecked tracks are removed; if no track in a section is checked, all tracks of that type are removed (the preview warns when all audio is removed);
   - `Esc` cancels with exit code `0`.
3. Choose the **output mode** with the radio list:
   1. Copy changed files to another directory (default) — the default destination is `<root>/../<root>-out`; `~` is expanded. Empty input accepts the default, `Ctrl+U` clears the line, `Esc` cancels.
   2. Back up originals as `<file>.bak` and replace.
   3. Replace originals in place.
4. Review the **preview** (files to process, unchanged, audio tracks to remove, subtitles to remove, mode, destination, and a warning if all audio will be removed). Press `y` to proceed; `n`, `Enter`, or `Esc` cancels.
5. **Processing** shows a per-file progress bar (`finished/total files`) plus the current file and each file's status, with no per-file percentage. Failures do not stop the remaining files. `Ctrl-C` cancels, removes the temporary file, prints a partial summary after the TUI exits, and exits with code `130`. Unchanged files stay untouched and are not copied or rewritten in any mode.

Colors are disabled automatically when output is not a terminal and when `NO_COLOR` is set.

When stdin or stdout is not a terminal (pipes, CI), `tracktrim` falls back to line-oriented prompts with the same wording and structure: press Enter or type `all` to keep all tracks, type `none` to remove all tracks of a type, or enter 1-based track numbers separated by commas or spaces, e.g. `2,3` or `2 3`. Processing prints plain `Processing`, `Done`, and `Failed` lines and the same summary.

## Safety

- Stream-copy remuxing only (`ffmpeg -c copy`); no re-encoding or quality loss.
- Output is written to a temporary `.tracktrim-*` file and validated before anything is replaced.
- Existing copy destinations and `.bak` backups are never overwritten.
- If a job fails (including a container that cannot hold the remaining streams without transcoding), the original file is left untouched.
- Temporary `.tracktrim-*` files are cleaned up on failure or cancellation.
- Pressing `Ctrl-C` cancels the current operation, removes the temporary file, prints a partial summary, and exits with code `130`.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success, nothing to do, or cancelled by the user at a prompt. |
| `1` | Scan/processing errors, failed jobs, or a fatal output-directory creation error. |
| `2` | Invalid arguments or path. |
| `127` | `ffmpeg` or `ffprobe` was not found in `PATH`. |
| `130` | Cancelled by signal (`SIGINT`). |

## License

MIT — see [LICENSE](LICENSE).
