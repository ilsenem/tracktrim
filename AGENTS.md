# tracktrim — agent guide

## Project

`tracktrim` is a terminal utility for removing unwanted audio and subtitle tracks from media files without re-encoding. It recursively scans a directory, groups files with identical ordered track sets, lets the user choose tracks interactively per group in a TTY TUI (Bubble Tea + Lip Gloss) or through line-oriented fallback prompts, and remuxes changed files with `ffmpeg -c copy` after validating the output. Three output modes exist: copy, backup + replace, and replace.

## Structure

- `cmd/tracktrim/` — CLI entry point; `main` wires `signal.NotifyContext` and calls `cli.Run`.
- `internal/media/` — directory discovery and `ffprobe` parsing.
- `internal/group/` — track grouping and job planning.
- `internal/remux/` — `ffmpeg` execution, output validation, commit/rollback.
- `internal/cli/` — Bubble Tea TUI, fallback prompts, preview, progress bar, exit codes.

Extend the owning package for new behavior; do not create a new package or abstraction for a single feature.

## Requirements

- Go 1.24 or newer. Approved third-party modules are `github.com/charmbracelet/bubbletea v1.3.11` and `github.com/charmbracelet/lipgloss v1.1.1` only; no other third-party modules, and no Bubble Tea/Lip Gloss v2 unless the Go minimum is explicitly raised. Use the standard library first for everything else; do not add a dependency without explicit agreement.
- Runtime requires `ffmpeg` and `ffprobe` in `PATH`; missing tools exit `127`.
- Release binaries target `darwin`, `linux`, and `windows` on `amd64` and `arm64`, built with `CGO_ENABLED=0`.
- Interactive TUI runs on terminals where stdin and stdout are TTYs and `TERM != dumb`; alternate-screen single-column screens only (no panels, splash screen, or `/` search screen). Colors use the Lip Gloss 16-color palette and respect `NO_COLOR`, auto-disabling on non-TTY output.
- Non-TTY fallback line prompts share the TUI labels and wording.
- Progress is a file-completion progress bar with no per-file or overall `%`.

## Development rules

- KISS and YAGNI: implement the smallest working change. No speculative abstractions, options, config, or compatibility shims. Delete dead code; prefer clear duplication over a costly abstraction.
- Idiomatic Go: run `gofmt`, keep functions focused, prefer early returns, and accept `io.Reader`/`io.Writer` and `context.Context` at boundaries.
- Errors: return errors, wrap with `%w` when preserving cause, use sentinel errors where callers branch (the `errCancelled` pattern), and report per-file failures without aborting unrelated work. Never silently drop errors.
- Context and cancellation: propagate `ctx` through scanning, probing, prompts, and remux. `Ctrl-C`/`SIGINT` cancels, removes the current temp file, prints a summary, and exits `130`. Keep `tea.WithoutSignalHandler()` plus the context watcher so in-flight remux cleanup finishes before quit.
- Exit-code contract: `0` success/nothing to do/user cancel at prompt; `1` scan/processing/failed jobs/fatal output-dir error; `2` invalid args/path; `127` missing `ffmpeg`/`ffprobe`; `130` signal cancellation.
- TUI invariants: groups are named `Group N`; the group selection screen lists audio and subtitles together; selection starts empty, `Space` toggles tracks to keep, `Enter` confirms, and an empty selection removes all tracks of that type; `Esc` cancels at a prompt (exit `0`), while `Ctrl-C`/signal cancels and exits `130` after active remux temp cleanup.
- Safety invariants that must not regress: never overwrite an existing destination or `.bak`; write output to a temporary `.tracktrim-*` file in the destination directory, validate stream count/codecs/`default`/`forced` dispositions/duration, then commit; verify source size and mtime before commit; restore `.bak` if replacement fails; never transcode or change container as a fallback; preserve original file permissions, chapters, and stream metadata.
- Tests: standard `testing` only; table-driven unit tests in the owning package; TUI model tests strip ANSI; integration tests use `//go:build integration` and real `ffmpeg`/`ffprobe`.
- Verification before finishing: `go test ./...`, `go test -race ./...`, and `go vet ./...`. Integration tests: `go test -race -tags=integration ./internal/cli` (requires `ffmpeg` and `ffprobe`).
- Documentation sync: on every change, verify `README.md` and `AGENTS.md` still match the project and update them in the same change — user-visible behavior, prompts and wording, requirements, dependencies, structure, and development rules. When the human explicitly changes a requirement, update its stated text too; do not leave stale docs.

## Git

- Conventional Commits for commit subjects: `feat:`, `fix:`, `docs:`, `test:`, `chore:`, `refactor:`, `perf:`. Imperative, concise summary; body explains why when useful.
- Commit your own verified changes without asking. Never push without explicit human approval (approval covers commits/branches and tags).
- Semver tags `vMAJOR.MINOR.PATCH`. Tag at a meaningful milestone or when the human explicitly asks to close a version; do not tag every commit.
- Use annotated tags (`git tag -a vX.Y.Z -m "..."`) whose message describes the release composition (features, fixes, breaking changes, user-visible changes).
- Publishing a `v*` tag triggers the release workflow, so only create/push the tag after approval.

## Release

CI runs unit, race, vet, and integration tests plus cross-compiles the six OS/arch targets. Pushing a `v*` tag runs GoReleaser using `.goreleaser.yaml` to publish archives and `checksums.txt`.
