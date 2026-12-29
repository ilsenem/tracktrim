# tracktrim

`tracktrim` is a terminal utility for removing unwanted audio and subtitle tracks from media files without re-encoding.

It recursively scans a directory, groups files with identical audio/subtitle track sets, lets you interactively choose which tracks to keep for each group, and remuxes only the changed files with `ffmpeg -c copy`. Video, audio, and subtitle streams keep their original encoded data; no GPU or software transcoding is involved.

## Features

- Recursive scanning with configurable depth (default: current directory and one level of subdirectories).
- Grouping by ordered audio and subtitle track sets, with per-group track selection.
- Stream-copy remuxing via `ffmpeg -c copy`; no re-encoding or quality loss.
- Preserves stream metadata, chapters, dispositions, and original file permissions.
- Output validation before replacing anything: stream count, codecs, `default`/`forced` flags, and duration are checked.
- Three output modes:
  - copy changed files to another directory;
  - back up originals as `<file>.bak` and replace;
  - replace originals in place.
- Existing destinations and backups are never overwritten.
- Temporary `.tracktrim-*` files are cleaned up on failure or cancellation.
- Works with line-oriented prompts on macOS, Linux, and Windows; no full-screen TUI required.

## Requirements

Runtime:

- `ffmpeg` and `ffprobe` available in `PATH`.

Building from source:

- Go 1.24 or newer.
- No third-party Go modules.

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

1. **Scan** the selected directory up to the requested depth.
2. Review the **group overview**. Files with the same ordered audio and subtitle tracks are grouped together as `G1`, `G2`, ...; the overview lists the track details for each group.
3. For every group and each non-empty track type, choose what to keep:
   - press Enter or type `all` to keep everything;
   - type `none` to remove all tracks of that type (removing all audio is allowed, with a warning in the preview);
   - enter 1-based track numbers separated by commas or spaces, e.g. `2,3` or `2 3`.
4. Choose the **output mode**:
   1. copy changed files to another directory (default) — the default destination is `<root>/../<root>-out`; `~` is expanded;
   2. back up originals as `<file>.bak` and replace;
   3. replace originals in place.
5. Review the preview (`files to process`, `unchanged`, tracks to remove, mode, destination) and confirm with `y` or `yes`.

Unchanged files are left untouched and are not copied or rewritten in any mode.

## Safety and behavior

- Remuxing uses explicit `-map 0:<index>` selections, `-map_metadata 0`, `-map_chapters 0`, and `-c copy`. Explicit stream dispositions preserve `default`/`forced` flags instead of letting `ffmpeg` synthesize them.
- Output is written to a temporary file in the destination directory, probed and validated, then committed.
- If a container cannot hold the remaining streams without transcoding (for example, an unsupported subtitle codec in MP4), that job fails and the original file is left untouched. There is no automatic container change or transcoding fallback.
- Existing copy destinations or backup files are reported as errors and never overwritten.
- The source file's size and modification time are checked before commit; if it changed during processing, the job fails.
- In backup mode, if replacing the original fails after the original was renamed to `.bak`, `tracktrim` attempts to restore the backup and reports both errors if restoration also fails.
- Pressing `Ctrl-C` cancels the current operation, removes the temporary file, prints a partial summary, and exits with code `130`.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success, nothing to do, or cancelled by the user at a prompt. |
| `1` | Scan/processing errors, failed jobs, or a fatal output-directory creation error. |
| `2` | Invalid arguments or path. |
| `127` | `ffmpeg` or `ffprobe` was not found in `PATH`. |
| `130` | Cancelled by signal (`SIGINT`). |

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
```

Integration tests require `ffmpeg` and `ffprobe` and are enabled with the `integration` build tag:

```sh
go test -race -tags=integration ./internal/cli
```

Project layout:

```text
cmd/tracktrim/       CLI entry point
internal/media/      directory discovery and ffprobe parsing
internal/group/      track grouping and job planning
internal/remux/      ffmpeg stream-copy execution, validation, commit/rollback
internal/cli/        prompts, preview, progress, exit codes
```

## Releasing

Push a version tag to trigger the release workflow:

```sh
git tag v0.1.0
git push origin v0.1.0
```

GoReleaser builds binaries for macOS, Linux, and Windows (`amd64` and `arm64`), creates archives and checksums, and publishes a GitHub Release.

## License

MIT — see [LICENSE](LICENSE).
