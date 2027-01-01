# gcmem

Go CLI for raw GameCube memory card images and GCI save files. The README covers usage;
`memory-card-format.md` is the format spec.

## Commands

```sh
go build -o gcmem ./cmd/gcmem
go vet ./... && go test ./...
bash tests/offline.sh "$PWD/gcmem"      # needs an ABSOLUTE path: the script cd's into a temp dir
gofmt -l .                              # should print nothing
```

## Rules

- **Tests make their own data** (`testGCI` in Go, `make_gci` in `offline.sh`). `test-files/`
  holds real saves, is gitignored, and no test may depend on it. Work on copies of those files.
- **No cgo.** The code should build for macOS, Linux and Windows.
- **Command output goes to the `stdout` writer** (`cmd/gcmem/term.go`), never `fmt.Print*` or
  `os.Stdout`. Warnings and prompts go to stderr.
- **Exit codes:** 0 ok, 1 runtime error, 2 usage error. Return `usagef(...)`/`usageError` for
  bad command lines and wrap cobra arg checks with `args(...)`; `errSilent` exits 1 without
  printing.
- **In `offline.sh`, write long output to a file before `grep -q`.** Piping it fails under
  `pipefail`, because grep closes the pipe early.
- When a command's behaviour changes, update its help text, the README and `offline.sh`.

## Layout

- `internal/gcmem`: the library, with no terminal I/O. `card.go` (loading, checksums, active
  copies, `Check`), `edit.go` (insert, delete, move, defrag), `entry.go` (directory entries,
  GCI files, text), `locked.go` (card-locked saves), `sections.go` (decoded view for `inspect`),
  `images.go` (banner and icon decoding, GIF output), `repair.go` (recovering damaged cards).
- `cmd/gcmem`: cobra commands. `commands.go`, `copy.go`, `inspect.go`, `images.go`, `show.go`, `animate.go`, `repair.go`, `term.go`, `main.go`.

## Behaviour to preserve

- **Two copies of the directory and BAT**, selected independently by signed update counter.
  Edits change a copy of the active one and write it over the inactive one (`commit`), so the
  previous state survives. `Defrag` rewrites both, because it moves the data. At counter
  0x7FFF both restart from the bottom, because the console doesn't handle wraparound.
- **Damage:** `Check` returns errors (the card can be read but every edit refuses) and
  warnings (edits allowed). One bad directory or BAT copy is only a warning, as on the console.
- **Identity** is game code + maker code + file name up to the first NUL. A card can't hold the
  same save twice; `insert` replaces it in its slot after asking.
- **Round trips are exact:** extracting an inserted save gives the same GCI except for the
  first block number, bytes after the file name's NUL (zeroed) and card-locked saves
  (re-signed). The copy counter is deliberately not increased, unlike in Dolphin.
- **`format` matches Dolphin byte for byte** for the same format time
  (`TestFormatMatchesDolphin`).
- Only `defrag` and `repair` make a backup (`CARD.bak`); they never overwrite an existing one.
- **`Repair` never loses a save silently.** It refuses and changes nothing, or leaves a card that
  passes `Check` and reports every save that is gone or may be wrong
  (`TestRepairRandomDamage`). A damaged copy that is newer is still used where it makes sense,
  because the older one can lead to a save's previous blocks.

## Out of scope for now

Left out of v1 on purpose: serial editing and GCS/SAV import. Ask before adding them.

## Releases

`.github/workflows/build.yml` tests on Linux, macOS and Windows. **Every push to `main` that
passes publishes a release**; pull requests only test and package. `VERSION` holds
`major.minor`, and CI appends the run number. `install.sh` downloads the packages by name
(`gcmem-macos-universal.tar.gz`, `gcmem-linux-x86_64.tar.gz`), so change both together.

## Verified by hand

- **Against Dolphin's memory card manager:** `insert` and `rm` gave the same bytes, apart from
  the copy counter and the directory checksums that cover it. This included reusing freed
  blocks, wrapping around at the end of the card and splitting a save.
- **On a real console,** through a MemCard PRO: a 59-block card made with `format`, `insert`,
  `rm` and `defrag` was accepted, and Super Mario Sunshine loaded its save and saved again.
  It did so again after `mv` had moved its save to slot 126 and swapped the other two.

Not verified:

- F-Zero GX and PSO re-signing on real saves
- Shift JIS cards on a console

These need the user; ask them to check a card again after changes to `edit.go`.
