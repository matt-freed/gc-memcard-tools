# gcmem

A command-line tool for GameCube memory card images. It lists, inspects, extracts,
inserts, moves and deletes saves in raw card images (`.raw`), and reads and writes
single saves as `.gci` files, the format that Dolphin and most other tools use.

## Usage

```
gcmem ls [-v] CARD                               List saves
gcmem inspect raw [-x] [-s N] CARD [SECTION]     Show a card's health and layout, or decode a section
gcmem inspect gci [-x] GCIFILE                   Show what a GCI file holds
gcmem extract [-o] CARD SLOT [OUTFILE]           Export a save to a GCI file
gcmem extract --all [-o] CARD [DIR]              Export every save into a directory
gcmem export-images [-f] [-o] CARD SLOT [DIR]    Export a save's banner and icon as pictures
gcmem export-images [-f] [-o] GCIFILE [DIR]      The same, from a GCI file
gcmem export-images --all [-f] [-o] CARD [DIR]   The same, for every save on a card
gcmem insert [-s N] [-o] CARD GCIFILE            Import a GCI file
gcmem insert [-o] CARD GCIFILE...                Import several GCI files
gcmem cp [-s N] [-o] FROM SLOT TO                Copy a save to another card
gcmem cp --all [-o] FROM TO                      Copy every save to another card
gcmem rm CARD SLOT                               Delete a save
gcmem mv CARD FROM TO                            Move a save to another slot (swaps if TO is occupied)
gcmem defrag CARD                                Pack saves together, cosmetic only (keeps CARD.bak)
gcmem format [--size BLOCKS] [--sjis] [-o] OUTFILE   Create an empty card (default 251 blocks)
```

Run `gcmem COMMAND --help` for each command's details. Exit codes are 0 for success,
1 for an error and 2 for a mistake in the command line.

### Example

```sh
gcmem format card.raw
gcmem insert card.raw 01-GMSE-super_mario_sunshine.gci
gcmem ls -v card.raw
gcmem extract --all card.raw saves/
gcmem inspect raw card.raw
```

### Inspecting

- `gcmem inspect raw CARD` shows whether the card is healthy and what each part of it holds.
  It exits with status 1 if the card is damaged.
- Add a `SECTION` to see just that part, with its fields decoded:

  | Section | Blocks | What it shows |
  |---|---|---|
  | `header` | 0 | The card's serial number, size and text encoding |
  | `dir` | 1–2 | The directory: each save's game, name, date, size and first block |
  | `bat` | 3–4 | The block allocation table: which blocks are free, and how the rest are linked |
  | `data` | 5 and up | Which blocks belong to which save (add `-x` for their contents) |

- `-s N` shows everything that belongs to the save in slot N. It can be combined with `dir`,
  `bat` or `data`, for example `gcmem inspect raw -s 0 card.raw dir`.
- `-x` adds the bytes. In hex dumps, `*` stands for rows that repeat the one above.
- The card keeps two copies of the directory and block allocation table. The older one is
  only summarized, unless you add `--all-copies`.

### Banners and icons

`gcmem export-images` writes the pictures that the console shows for a save, named after its
GCI file:

- `NAME-banner.png`: the banner, 96×32 pixels.
- `NAME-icon.png`: the icon, 32×32 pixels, if it is a still picture.
- `NAME-icon.gif`: the icon, if it is animated, at the speed the console plays it.

GIF can't hold everything that an icon can: partly transparent pixels become opaque or
transparent, and each frame can have at most 255 colors. Add `--frames` to also get each frame
exactly, as `NAME-icon-1.png` and so on. The banner and still icons are always exact.

### Importing saves

`gcmem insert` takes one or more GCI files, named one by one, with a wildcard, or both:

```sh
gcmem insert card.raw zelda.gci                       # one file
gcmem insert -s 5 card.raw zelda.gci                  # one file, into slot 5
gcmem insert card.raw zelda.gci sunshine.gci          # several files
gcmem insert card.raw saves/*.gci                     # every GCI file in a folder
gcmem insert card.raw saves/*GMSE*.gci zelda.gci      # a mix
```

- Wildcards work on Windows too. A folder on its own (`saves/`) is not accepted, and
  `saves/*.gci` doesn't look in subfolders.
- Saves go to the first empty slots, in the order given. `-s` works with one file only.
- A save that the card already has with the same contents is left alone. You are asked about
  each one that differs, unless you add `-o` to replace them all.
- With several files, if any can't be read, or the saves don't all fit, nothing is imported.

### Copying between cards

`gcmem cp` copies saves straight from one card to another, of any size. `FROM` is never changed.
For example, to move everything to a bigger card:

```sh
gcmem format --size 1019 big.raw
gcmem cp --all small.raw big.raw
```

With `--all`, saves that are already on `TO` with the same contents are left alone, so it can
be repeated. You are asked about each save that differs; answer no to keep the one on `TO`. If
the saves don't all fit, nothing is copied.

## Good to know

- **Edits happen in place.** `insert`, `cp`, `rm`, `mv` and `defrag` change the card file.
  Only `defrag` makes a backup, so keep your own copies of cards you care about.
- **Slots** are the card's 127 directory entries, numbered 0–126.
- **A card holds only one copy of a save.** Two saves are the same if their game code,
  maker code and file name match, whatever their contents. `insert` and `cp` ask before
  they replace a save. In scripts use `-o`, because an unanswered question counts as "no".
- **A round trip preserves a save**, including its copy counter, which Dolphin increases on
  import. Only the first block number in the header changes, since it depends on the card.
- **Card-locked saves:** F-Zero GX and Phantasy Star Online tie a save to one memory card.
  `insert` and `cp` re-sign those saves for the new card, as Dolphin does.
- **Damaged cards** can be listed, inspected and extracted from as far as possible, but not
  modified. The exception is a card with one bad copy of its directory or block allocation
  table: the other copy is used, as on the console.
- **`defrag` erases free blocks**, and with them what is left of deleted saves. `CARD.bak`
  keeps a copy.
- **Save data is not checked.** Many games have their own checksums, which only the game knows.

Not supported: GameShark `.gcs` and MaxDrive `.sav` files, and repairing damaged cards.

## Downloads

Prebuilt binaries are on the [Releases page](https://github.com/matt-freed/gc-memcard-tools/releases).
A new release is published automatically after every successful build of `main`.

On macOS or Linux x86-64, install or update to the latest release with:

```sh
curl -fsSL https://raw.githubusercontent.com/matt-freed/gc-memcard-tools/main/install.sh | sh
```

This installs to `~/.local/bin`; set `PREFIX` to change it.

| File | Platform |
|---|---|
| `gcmem-macos-universal.tar.gz` | macOS (Apple Silicon and Intel) |
| `gcmem-linux-x86_64.tar.gz` | Linux x86-64 |
| `gcmem-windows-x86_64.zip` | Windows x64 |

The macOS binary isn't signed by a registered Apple developer, so macOS blocks it if you
download it in a browser. The install command avoids this. Otherwise, run
`xattr -d com.apple.quarantine gcmem` to allow it.

Versions are numbered `<major>.<minor>.<build>`: the first two come from the `VERSION` file,
and the last is the CI run number.

## Building

You need [Go](https://go.dev/dl/) (see `go.mod` for the version).

```sh
go build ./cmd/gcmem                  # produces ./gcmem
go test ./...                         # unit tests
bash tests/offline.sh "$PWD/gcmem"    # end-to-end tests
```

## Layout

- `cmd/gcmem/` is the command-line tool.
- `internal/gcmem/` handles card images, their filesystem and GCI files.
- `memory-card-format.md` describes the file formats.

## License

MIT (see `LICENSE`).
