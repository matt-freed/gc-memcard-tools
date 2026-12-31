# GameCube Memory Card Formats: RAW Images and GCI Files

This describes how a GameCube memory card stores saves, and the two kinds of
file used to keep them on a computer:

- **RAW** (`.raw`): a byte-for-byte image of a whole memory card.
- **GCI** (`.gci`): a single save, copied off a card.

A few notes headed **This tool** say what `gcmem` does where the format leaves a
choice.

## The big picture

A memory card works like a small disk. It is divided into **blocks** of 8 KiB, the same
"blocks" that games mention when they say how much space a save needs. The first
five blocks are bookkeeping, and the rest hold saves:

```
block   0         1           2           3       4       5 ... end
      +--------+-----------+-----------+-------+-------+------------------+
      | header | directory | directory |  BAT  |  BAT  |  save data       |
      |        |  copy 0   |  copy 1   | copy 0| copy 1|                  |
      +--------+-----------+-----------+-------+-------+------------------+
```

- The **header** describes the card itself: its size, serial number and text
  encoding.
- The **directory** lists the saves: which game each belongs to, its name, its
  size and the block where it starts.
- The **block allocation table (BAT)** says which blocks are free, and for each
  used block, which block comes next.
- There are **two copies** of the directory and BAT. Each update is written over
  the older copy, so if the power fails halfway, the previous copy is still good.

To read a save, look it up in the directory to get its first block, then follow
the BAT from block to block until the end.

### Example: finding a save

Suppose the directory has an entry with `first_block` = 5 and `block_count` = 3,
and the BAT holds:

| Block | BAT value | Meaning |
|---:|---|---|
| 5 | `0x0006` | Continues in block 6 |
| 6 | `0x0009` | Continues in block 9 |
| 7 | `0x0000` | Free |
| 8 | `0x0000` | Free |
| 9 | `0xFFFF` | Last block of the save |

The save is blocks 5, 6 and 9, joined in that order: 3 blocks, as the directory
says. In the image they are at offsets `0xA000`, `0xC000` and `0x12000` (the
block number times `0x2000`).

A GCI file of this save would be its 64-byte directory entry followed by those
three blocks.

### Terminology

| Term | Meaning | Also called |
|---|---|---|
| block | 8 KiB (`0x2000` bytes), the unit in which space is given out | sector |
| system blocks | Blocks 0–4: header, directories and BATs | reserved area |
| user block | Any block from 5 up, which can hold save data | data block |
| save | One game's saved data, with its directory entry | file, game file |
| slot | A position in the directory, 0–126. Not to be confused with the console's memory card slots A and B | directory index |
| directory entry | The 64 bytes that describe one save | `DEntry` (in Dolphin) |
| BAT | Block allocation table | block map, FAT |
| chain | A save's blocks, in the order that the BAT links them | linked list |
| active copy | The directory or BAT copy that is in use, normally the newer one | current copy |
| update counter | A number in each copy that tells which is newer | |
| flash ID | A unique number built into each physical card | |
| Mbit | Megabit. Card sizes are given in these; 1 Mbit is 16 blocks | |

## 1. Conventions

How to read the numbers and tables in the rest of this document.

- All multi-byte integers are **big-endian** unless stated otherwise.
- `u8`/`u16`/`u32`/`u64` are unsigned; `s16` is signed two's complement.
- Offsets and sizes are in bytes. Ranges written `[a, b)` exclude `b`.
- Structures are packed, with no implicit padding.
- A **block** is `0x2000` (8192) bytes. It is the unit of allocation.
- A **block number** counts from the start of the card, so block 0 is the header and block 5 is the first user block.
- Bit 0 is the least significant bit.
- **GameCube epoch**: 2000-01-01 00:00:00, in the console's local time (no time zone is stored). Unix time = GameCube seconds + 946684800, ignoring time zone.

## 2. RAW card image

A RAW file is exactly what is in the card's memory, from the first byte to the last.
This section goes through it in order: the header, the directory, the BAT and the
save data.

### 2.1 Size

A RAW file has no file header, magic number or footer. Its size is exactly the card's capacity,
which is the first thing to check:

```
total_blocks = size_mbit * 16
file_size    = total_blocks * 0x2000 = size_mbit * 0x20000
user_blocks  = total_blocks - 5
```

| `size_mbit` | Total blocks | User blocks | File size |
|---:|---:|---:|---:|
| 4 (`0x04`) | 64 | 59 | 524,288 (`0x80000`) |
| 8 (`0x08`) | 128 | 123 | 1,048,576 (`0x100000`) |
| 16 (`0x10`) | 256 | 251 | 2,097,152 (`0x200000`) |
| 32 (`0x20`) | 512 | 507 | 4,194,304 (`0x400000`) |
| 64 (`0x40`) | 1024 | 1019 | 8,388,608 (`0x800000`) |
| 128 (`0x80`) | 2048 | 2043 | 16,777,216 (`0x1000000`) |

The official cards are the 59-block, 251-block and 1019-block sizes. Readers should
reject any size that is not in the table.

### 2.2 Layout

The first five blocks are always the same, whatever the card's size.

| Block | Offset | Contents |
|---:|---:|---|
| 0 | `0x0000` | Header |
| 1 | `0x2000` | Directory, copy 0 |
| 2 | `0x4000` | Directory, copy 1 |
| 3 | `0x6000` | Block allocation table (BAT), copy 0 |
| 4 | `0x8000` | Block allocation table (BAT), copy 1 |
| 5 … | `0xA000` | User data |

Block `n` is at file offset `n * 0x2000`.

The two directory copies and two BAT copies are not simple mirrors. An update is written to the older copy, so the previous state survives an interrupted write. See [2.7](#27-selecting-the-active-directory-and-bat).

### 2.3 Checksums

Checksums reveal damage, such as an update that was cut short. Each system block
stores two: the sum of its 16-bit words, and the sum of the same words with every bit
flipped. A block is valid only if both match.

The header, directories and BATs all use the same pair of 16-bit checksums:

```python
def checksums(data):                    # len(data) must be even
    total = inverse = 0
    for i in range(0, len(data), 2):
        word = (data[i] << 8) | data[i + 1]
        total   = (total   + word)            & 0xFFFF
        inverse = (inverse + (word ^ 0xFFFF)) & 0xFFFF
    if total   == 0xFFFF: total   = 0
    if inverse == 0xFFFF: inverse = 0
    return total, inverse
```

| Structure | Bytes covered (within block) | Checksum at | Inverse at |
|---|---|---:|---:|
| Header | `[0x0000, 0x01FC)` | `0x01FC` | `0x01FE` |
| Directory | `[0x0000, 0x1FFC)` | `0x1FFC` | `0x1FFE` |
| BAT | `[0x0004, 0x2000)` | `0x0000` | `0x0002` |

User data blocks have no filesystem-level checksum. Many games embed their own.

### 2.4 Header (block 0)

The header is written when the card is formatted and doesn't change when saves do. To
read saves from an image, only `size_mbit` and `encoding` matter.

| Offset | Size | Type | Field | Description |
|---:|---:|---|---|---|
| `0x0000` | 12 | u8[12] | `serial` | Derived from the card's flash ID and the format time ([2.4.1](#241-serial-generation)) |
| `0x000C` | 8 | u64 | `format_time` | Time of formatting ([2.4.2](#242-field-notes)) |
| `0x0014` | 4 | u32 | `sram_bias` | Console RTC bias at time of formatting |
| `0x0018` | 4 | u32 | `sram_language` | Console language setting at time of formatting |
| `0x001C` | 4 | u32 | `dtv_status` | Video Interface DTV status register (`0xCC00206E`) at time of formatting |
| `0x0020` | 2 | u16 | `device_id` | 0 = formatted in slot A, 1 = slot B. Often 0 regardless |
| `0x0022` | 2 | u16 | `size_mbit` | Card capacity in megabits. Must match the file size |
| `0x0024` | 2 | u16 | `encoding` | 0 = Windows-1252, 1 = Shift JIS. Treat any nonzero value as Shift JIS |
| `0x0026` | 468 | u8[] | unused | `0xFF` |
| `0x01FA` | 2 | u16 | `update_counter` | Apparently unused; `0xFFFF` |
| `0x01FC` | 2 | u16 | `checksum` | See [2.3](#23-checksums) |
| `0x01FE` | 2 | u16 | `checksum_inv` | See [2.3](#23-checksums) |
| `0x0200` | 7680 | u8[] | unused | `0xFF` |

`encoding` applies to text throughout the card, including file names and save comments.

#### 2.4.1 Serial generation

The serial ties a card's contents to the physical card. It is made by adding
pseudo-random numbers, which start from the format time, to the card's flash ID.

`flash_id` is the 12-byte unique ID of the physical card, which the console caches in SRAM. It is not stored directly in the image.

```python
r = format_time                                       # 64-bit unsigned, wraps
for i in range(12):
    r = ((r * 0x41C64E6D + 0x3039) mod 2**64) >> 16
    serial[i] = (flash_id[i] + r) & 0xFF
    r = ((r * 0x41C64E6D + 0x3039) mod 2**64) >> 16
    r = r & 0x7FFF
```

The console uses this relationship to check that a card's contents belong to the card. An image restored to a different physical card therefore needs its header regenerated. Dolphin works the other way around: it recovers the flash ID from the image by inverting the algorithm, and places it in emulated SRAM.

#### 2.4.2 Field notes

- **`format_time`**: the console writes an `OSTime` value, meaning ticks of the 40.5 MHz time base since the GameCube epoch. Dolphin writes whole *seconds* since the epoch when it creates a card. The field is only an input to the serial algorithm, so either is valid, but do not assume a unit when displaying it.
- **`sram_bias`**: Dolphin copies this field without byte swapping. Treat it as opaque unless you need it.
- **All-zero serials and format times** occur in emulator- and tool-made images and are not an error.

#### 2.4.3 Card serial numbers used by games

These are not the `serial` field above, but two numbers worked out from the header.

Some games tie saves to a card using two 32-bit values: the XOR of alternating words of the first `0x20` header bytes.

```
w[0..7] = first 32 header bytes as eight big-endian u32
serial1 = w[0] ^ w[2] ^ w[4] ^ w[6]
serial2 = w[1] ^ w[3] ^ w[5] ^ w[7]
```

See [section 6](#6-card-locked-saves).

### 2.5 Directory (blocks 1 and 2)

The directory is the card's list of saves. It has room for 127 entries, followed by a
counter that tells which copy is newer, and checksums.

| Offset | Size | Type | Field | Description |
|---:|---:|---|---|---|
| `0x0000` | `0x1FC0` | entry[127] | `entries` | 127 directory entries, `0x40` bytes each ([section 3](#3-directory-entry)) |
| `0x1FC0` | `0x3A` | u8[] | unused | `0xFF` |
| `0x1FFA` | 2 | **s16** | `update_counter` | Incremented on each update |
| `0x1FFC` | 2 | u16 | `checksum` | See [2.3](#23-checksums) |
| `0x1FFE` | 2 | u16 | `checksum_inv` | See [2.3](#23-checksums) |

A card holds at most **127 saves**, whatever its capacity.

An entry is empty when its first four bytes (game code) are `FF FF FF FF`. Deleted entries are filled entirely with `0xFF`. Used entries are not necessarily contiguous, so scan all 127.

### 2.6 Block allocation table (blocks 3 and 4)

The BAT records which blocks are free and links each save's blocks into a chain. It
doesn't say which save a chain belongs to; the directory does that by giving its first
block.

| Offset | Size | Type | Field | Description |
|---:|---:|---|---|---|
| `0x0000` | 2 | u16 | `checksum` | See [2.3](#23-checksums) |
| `0x0002` | 2 | u16 | `checksum_inv` | See [2.3](#23-checksums) |
| `0x0004` | 2 | **s16** | `update_counter` | Incremented on each update |
| `0x0006` | 2 | u16 | `free_blocks` | Number of free user blocks |
| `0x0008` | 2 | u16 | `last_allocated` | Block number most recently allocated; 4 on an empty card |
| `0x000A` | `0x1FF6` | u16[4091] | `map` | One entry per user block |

`map[0]` describes block 5, so the entry for block `n` is `map[n - 5]`. Because the map starts at `0x0A`, this simplifies to **byte offset `n * 2` within the BAT block**.

| Value | Meaning |
|---:|---|
| `0x0000` | Block is free |
| `0xFFFF` | Block is allocated and is the last in its save |
| other | Block is allocated; the value is the block number of the next block |

Valid next-block values are `5 … total_blocks - 1`. Map entries beyond the card's capacity must be `0`.

A save's blocks form a singly linked list starting at the directory entry's `first_block`. They may be fragmented and in any order:

```python
def file_blocks(entry, bat, total_blocks):
    blocks, n = [], entry.first_block
    for _ in range(entry.block_count):
        if not 5 <= n < total_blocks:
            raise ValueError("corrupt chain")
        blocks.append(n)
        n = u16(bat, n * 2)
    if n != 0xFFFF:
        raise ValueError("chain length does not match block_count")
    return blocks
```

Bounding the loop by `block_count` also protects against cyclic chains.

### 2.7 Selecting the active directory and BAT

Before reading anything else, work out which copy of the directory and which copy of
the BAT to use. In short: ignore damaged copies, then take the one with the higher
update counter.

The directory and BAT are selected **independently**; the active pair may be, for example, directory 1 and BAT 0.

1. Validate each of the four blocks: its checksums must match and, for a BAT, `free_blocks` must equal the number of zero map entries within the card's capacity.
2. If two or more of the four blocks are invalid, the GameCube BIOS treats the card as corrupted, even if one valid directory and one valid BAT remain. A recovery tool may choose to be more lenient.
3. If exactly one is invalid, copy the other block of the same type over it, increment the copy's update counter and recompute its checksums.
4. For each type, compare update counters as **signed** 16-bit values. Copy 0 is active if `counter0 >= counter1`; otherwise copy 1 is active.
5. Check that the active pair agree: every used entry's chain must be exactly `block_count` long. If not, the card is corrupted. The BIOS does not try other combinations.

For example, if the directory copies have counters 54 and 53, and the BAT copies 4 and
5, then directory copy 0 and BAT copy 1 are active. The other two describe the card as
it was before the last change.

The BIOS does not handle counter wraparound: `0x7FFF` beats `0x8000` (−32768), even though the latter is newer.

**This tool** avoids the problem: when an active counter is at `0x7FFF`, it sets that
copy to 0 and the new one to 1.

### 2.8 User data blocks

These hold the saves themselves.

Block contents belong to the game that owns the save. Free blocks have undefined contents: often `0xFF`, but frequently leftovers from deleted saves.

## 3. Directory entry

A directory entry is everything the card knows about one save: which game it belongs
to, its name, its size, where it starts, and how to find its icon and title.

This 64-byte (`0x40`) structure is used in both the card directory and the GCI header.

| Offset | Size | Type | Field | Description |
|---:|---:|---|---|---|
| `0x00` | 4 | char[4] | `game_code` | e.g. `GMSE`. The fourth character is usually the region. `FF FF FF FF` = empty entry |
| `0x04` | 2 | char[2] | `maker_code` | e.g. `01` = Nintendo |
| `0x06` | 1 | u8 | unused | `0xFF` |
| `0x07` | 1 | u8 | `banner_flags` | Banner format and animation mode ([3.1](#31-banner_flags-0x07)) |
| `0x08` | 32 | char[32] | `filename` | Internal file name, NUL-padded. May fill all 32 bytes with no terminator |
| `0x28` | 4 | u32 | `modified_time` | Last modified, in **seconds** since the GameCube epoch |
| `0x2C` | 4 | u32 | `image_offset` | Offset of the banner/icon data in the save data; `0xFFFFFFFF` = none |
| `0x30` | 2 | u16 | `icon_format` | 2 bits per frame ([3.2](#32-icon_format-and-icon_speed)) |
| `0x32` | 2 | u16 | `icon_speed` | 2 bits per frame ([3.2](#32-icon_format-and-icon_speed)) |
| `0x34` | 1 | u8 | `permissions` | See [3.3](#33-permissions-0x34) |
| `0x35` | 1 | u8 | `copy_counter` | Number of times the save has been copied |
| `0x36` | 2 | u16 | `first_block` | First block number **on the card** (≥ 5). Not meaningful in a GCI |
| `0x38` | 2 | u16 | `block_count` | Length of the save data in blocks |
| `0x3A` | 2 | u16 | unused | `0xFFFF` |
| `0x3C` | 4 | u32 | `comments_offset` | Offset of the comments in the save data; `0xFFFFFFFF` = none |

The fields fall into three groups:

- **Whose save it is:** `game_code`, `maker_code` and `filename`.
- **Where its data is:** `first_block` and `block_count`.
- **How the console's memory card screen shows it:** the banner, icon and comment
  fields, `modified_time` and `permissions`.

`image_offset` and `comments_offset` are relative to the start of the **save data** (the file's blocks joined in chain order), not to the card, the GCI file or this entry.

libogc's card API only accepts an `image_offset` below 512 and a `comments_offset` whose 64 bytes lie within a single block. Writers should follow both limits; readers need not enforce them.

### 3.1 `banner_flags` (`0x07`)

The banner is the wide picture shown next to a save. This byte gives its format, and also
how the save's icon is animated.

| Bits | Meaning |
|---|---|
| 0–1 | Banner format: 0 = none, 1 = CI8, 2 = RGB5A3, 3 = none |
| 2 | Icon animation order: 0 = loop (`abcabc`), 1 = ping-pong (`abcbabcb`) |
| 3–7 | Apparently unused |

### 3.2 `icon_format` and `icon_speed`

An icon is an animation of up to eight frames. These two fields give each frame's pixel
format and how long it stays on screen.

Each field packs eight 2-bit values, one per frame. Frame 0 is in bits 0–1 and frame 7 in bits 14–15:

```
format[i] = (icon_format >> (2 * i)) & 3
speed[i]  = (icon_speed  >> (2 * i)) & 3
```

| Value | `format[i]` | `speed[i]` |
|---:|---|---|
| 0 | No image stored for this frame | End of animation |
| 1 | CI8, palette shared between frames | Frame lasts 4 video frames |
| 2 | RGB5A3 | Frame lasts 8 video frames |
| 3 | CI8, with its own palette | Frame lasts 12 video frames |

The **first frame with speed 0** ends the animation. If `format[0]` is 0, treat the save as having no icon.

A frame can have a nonzero speed but format 0 (*Luigi's Mansion* and *Pikmin* do this). It occupies no image data but still takes up time. Display the next later frame that has an image, or a transparent frame if there is none.

### 3.3 `permissions` (`0x34`)

These bits limit what other games and the console's memory card screen may do with a save.

| Bit | Mask | Meaning |
|---:|---:|---|
| 2 | `0x04` | Public: readable by any game |
| 3 | `0x08` | No copy: the BIOS will not copy the save |
| 4 | `0x10` | No move: the BIOS will not move the save |

### 3.4 Save identity

This decides whether two saves count as the same one.

`game_code`, `maker_code` and `filename` together identify a save. A card must not contain two saves with the same identity.

The BIOS compares all 32 `filename` bytes, but games generally treat the name as a NUL-terminated string, and the BIOS misbehaves when names differ only after the NUL. Implementations should compare up to the first NUL and write zeros after it.

## 4. Embedded comments and images

The title, description, banner and icon that the console shows are stored inside the
save data, not in the directory. The directory entry only says where they start.

### 4.1 Comments

The comments are two lines of text, such as `Super Mario Sunshine` and
`12/30 Save Data`.

At `comments_offset` there are 64 bytes:

| Offset | Size | Description |
|---:|---:|---|
| `0x00` | 32 | First line, usually the game title |
| `0x20` | 32 | Second line, usually a description of the save |

Each is NUL-padded and may have no terminator. The encoding is given by the card header. A GCI does not record it; `game_code[3] == 'J'` suggests Shift JIS, but this is only a heuristic.

### 4.2 Image data layout

All of a save's pictures are stored in one run, so finding one means adding up the sizes
of those before it.

Starting at `image_offset`, with no padding between items:

1. The banner, if present.
2. Icon frames in order, up to the end of the animation.
3. The shared icon palette, if any frame has format 1.

| Item | Pixels | Format | Size |
|---|---|---|---:|
| Banner | 96×32 | CI8 | 3072 pixels + 512 palette = 3584 (`0xE00`) |
| Banner | 96×32 | RGB5A3 | 6144 (`0x1800`) |
| Icon frame | 32×32 | 0: none | 0 |
| Icon frame | 32×32 | 1: CI8, shared palette | 1024 (`0x400`) |
| Icon frame | 32×32 | 2: RGB5A3 | 2048 (`0x800`) |
| Icon frame | 32×32 | 3: CI8, own palette | 1024 pixels + 512 palette = 1536 (`0x600`) |
| Shared palette | – | 256 × RGB5A3 | 512 (`0x200`) |

A palette always follows its pixels. The single shared palette comes after **all** frames, whatever their formats.

> libogc's `__card_updateiconoffsets` advances 3072 bytes for an RGB5A3 icon frame. That is incorrect; 2048 is right.

### 4.3 Pixel formats

Pixels are stored either directly as colors (RGB5A3) or as positions in a list of 256
colors, called a palette (CI8).

**RGB5A3** is a big-endian u16 with two modes:

| Bit 15 | Layout | Alpha |
|---:|---|---|
| 1 | `1RRRRRGG GGGBBBBB` | Opaque |
| 0 | `0AAARRRR GGGGBBBB` | 3-bit: 0 = transparent, 7 = opaque |

Scale each component to 8 bits: 5-bit as `v * 255 / 31`, 4-bit as `v * 17`, 3-bit as `v * 255 / 7`.

**CI8** is one byte per pixel, indexing a 256-entry RGB5A3 palette.

### 4.4 Tiling

Pixels are not stored row by row across the whole picture. It is cut into small
rectangles, called tiles, and each tile is stored in full before the next.

Tiles run left to right, then top to bottom; pixels within a tile do the same. Each tile is 32 bytes.

| Format | Tile size (w×h) |
|---|---|
| CI8 | 8×4 |
| RGB5A3 | 4×4 |

```python
def pixel_index(x, y, width, tile_w, tile_h=4):
    tile = (y // tile_h) * (width // tile_w) + (x // tile_w)
    return tile * tile_w * tile_h + (y % tile_h) * tile_w + (x % tile_w)
```

Multiply the result by 2 to get a byte offset for RGB5A3.

## 5. GCI file

A GCI file holds one save, so that it can be backed up, shared or put on another card.
It is the save's directory entry followed by its data, with nothing added.

### 5.1 Layout

| Offset | Size | Contents |
|---:|---:|---|
| `0x00` | `0x40` | Directory entry ([section 3](#3-directory-entry)) |
| `0x40` | `block_count * 0x2000` | Save data: the save's blocks in chain order |

There is no magic number, checksum or footer.

```
file_size = 0x40 + block_count * 0x2000
```

An offset `o` from the directory entry (`image_offset`, `comments_offset`) is at `0x40 + o` in the GCI file.

### 5.2 Validation

A GCI has no signature to recognize it by, so check that its size and header agree:

- `file_size % 0x2000` must be `0x40`.
- `block_count` must match the file size and be nonzero.
- `game_code` must not be `FF FF FF FF`.
- Ignore `first_block`. It is a leftover from the source card and may be 0, 5 or anything else.

### 5.3 File name

The host file name carries no meaning; a save's identity comes from the header. Dolphin's convention is:

```
{maker_code}-{game_code}-{filename}.gci        e.g. 01-GMSE-super_mario_sunshine.gci
```

`filename` is cut at the first NUL, and characters that are not allowed in host file names are
escaped as `__xx__`, where `xx` is the character code in hex (`/` becomes `__2f__`). An
existing `__` becomes `__5f____5f__`.

### 5.4 Similar formats

Devices that copied saves to a computer used their own kinds of file.

They hold the same data behind a different header. The remainder `file_size % 0x2000` tells them apart:

| Format | Remainder / header size | Magic at `0x00` | Directory entry at | Differences |
|---|---:|---|---:|---|
| GCI | `0x40` | none | `0x00` | – |
| GCS (GameShark) | `0x150` | `GCSAVE` | `0x110` | `block_count` is unreliable (usually 1); derive it from the file size |
| SAV (MaxDrive) | `0xC0` | `DATELGC_SAVE` | `0x80` | Some entry bytes are swapped |

For SAV, swap the bytes at each of these entry offsets with the following byte: `0x06, 0x2C, 0x2E, 0x30, 0x32, 0x34, 0x36, 0x38, 0x3A, 0x3C, 0x3E`.

**This tool** reads only GCI, and refuses GCS and SAV files.

## 6. Card-locked saves

A few games store the card's serial numbers ([2.4.3](#243-card-serial-numbers-used-by-games)) inside a save and reject it on another card. When importing such a save, patch it for the destination card. Offsets below are relative to the save data, and all values are big-endian.

### 6.1 F-Zero GX

Applies when `filename` is `f_zero.dat` and `block_count` is 4.

| Offset | Type | Value |
|---:|---|---|
| `0x2066` | u16 | `serial1 >> 16` |
| `0x2060` | u16 | `serial1 & 0xFFFF` |
| `0x7580` | u16 | `serial2 >> 16` |
| `0x2200` | u16 | `serial2 & 0xFFFF` |
| `0x0000` | u16 | Checksum, computed after the fields above |

The checksum is a CRC-16 over `[0x0002, 0x8000)`: reflected polynomial `0x8408`, initial value `0xFFFF`, final result inverted.

### 6.2 Phantasy Star Online

Applies when `filename` is `PSO_SYSTEM` (Episodes I & II) or `PSO3_SYSTEM` (Episode III).

| Offset | Type | Value |
|---:|---|---|
| `0x2158` | u32 | `serial1` |
| `0x215C` | u32 | `serial2` |
| `0x2048` | u32 | Checksum, computed after the fields above |

The checksum is a CRC-32 over `[0x204C, 0x2164)` for `PSO_SYSTEM` or `[0x204C, 0x2174)` for `PSO3_SYSTEM`: reflected polynomial `0xEDB88320`, initial register `0xDEBB20E3`, final result inverted.

## 7. Operations

How to change a card. Every change follows the same pattern, which keeps the previous
state intact until the new one is complete.

Each update below modifies a copy of the *active* directory or BAT, increments its `update_counter`, recomputes its checksums, and writes it over the *inactive* copy, which then becomes active.

### 7.1 Format a card

Formatting creates an empty card.

1. **Header**: fill the block with `0xFF`, set the fields at `0x0000`–`0x0025`, then compute the checksums.
2. **Directories**: fill both blocks with `0xFF`, set `update_counter`, then compute the checksums.
3. **BATs**: fill both blocks with `0x00`, set `update_counter`, `free_blocks = user_blocks` and `last_allocated = 4`, then compute the checksums.
4. **User blocks**: contents do not matter; `0xFF` is conventional.

Initial counters may be 0 in both copies (Dolphin) or 0 and 1 (seen in other images).

**This tool** uses 0 in both copies, an all-zero flash ID and a format time in seconds,
which gives the same bytes as Dolphin.

Test values: an empty directory with counter 0 has checksums `F003 0000`. An empty 251-block BAT with counter 0 has checksums `00FF EF03`.

### 7.2 Export a save (RAW → GCI)

Exporting copies a save off the card, which doesn't change.

1. Select the active directory and BAT ([2.7](#27-selecting-the-active-directory-and-bat)).
2. Write the 64-byte directory entry.
3. Follow the BAT chain from `first_block`, writing each block in order.

### 7.3 Import a save (GCI → RAW)

Importing finds room for a save, writes its data, then records it in the BAT and
directory.

1. Validate the GCI ([5.2](#52-validation)).
2. Check that the card has a free directory entry, at least `block_count` free blocks, and no save with the same identity ([3.4](#34-save-identity)).
3. Patch the save data if it is card-locked ([section 6](#6-card-locked-saves)).
4. Choose `block_count` free blocks and write the save data to them. The usual method is to search upward from `last_allocated`, wrapping around to block 5.
5. Update the BAT: link the blocks, end the chain with `0xFFFF`, subtract `block_count` from `free_blocks`, and set `last_allocated` to the last block used.
6. Update the directory: copy the entry into the first empty slot and set `first_block`. Dolphin also increments `copy_counter`.

**This tool** leaves `copy_counter` alone, so that exporting an imported save gives back
the same file. If the card already has the save, it offers to replace it in the same slot.

### 7.4 Delete a save

Deleting only forgets where the save was. Its data stays in the blocks until something
overwrites it.

1. Update the BAT: set every entry in the save's chain to 0 and add `block_count` to `free_blocks`.
2. Update the directory: fill the 64-byte entry with `0xFF`.

### 7.5 Move a save to another slot

Slots only decide the order of the directory, so nothing else is affected: swap the two
64-byte entries in the directory. The BAT and the save data stay the same.

### 7.6 Defragment

A save works the same wherever its blocks are, so the format has no need for this. It only
makes an image tidier.

**This tool** moves saves to the lowest slots and packs their data from block 5 up, in slot
order. It fills free blocks with `0xFF`. Since the data moves, the older directory and BAT
would point to the wrong blocks, so it rewrites both copies of each.

## 8. Validation checklist for RAW images

Everything a reader should check before trusting an image, in order.

| Check | On failure |
|---|---|
| File size is one of the six valid sizes | Reject |
| Header checksums match | Reject |
| Header `size_mbit` matches the file size | Reject |
| At most one of the four directory/BAT blocks is invalid | Reject, or attempt recovery |
| Every used entry's chain length equals `block_count` | Reject, or attempt recovery |
| Unused header and directory areas are `0xFF` | Warn only |
| BAT entries beyond the card's capacity are 0 | Warn only |

Dolphin does not check for allocated blocks that no save reaches, or for blocks shared by two saves. A strict validator should check both.

**This tool** refuses to modify a card that fails a "Reject" check or has saves that share
blocks, but still reads what it can. Blocks that no save reaches only cause a warning.

## 9. References

- Dolphin Emulator, `Source/Core/Core/HW/GCMemcard/`: [`GCMemcard.h`](https://raw.githubusercontent.com/dolphin-emu/dolphin/master/Source/Core/Core/HW/GCMemcard/GCMemcard.h), [`GCMemcard.cpp`](https://raw.githubusercontent.com/dolphin-emu/dolphin/master/Source/Core/Core/HW/GCMemcard/GCMemcard.cpp), `GCMemcardUtils.cpp`, `GCMemcardRaw.cpp`, `GCMemcardDirectory.cpp`
- Dolphin Emulator, `Source/Core/Common/ColorUtil.cpp` (image decoding)
- libogc, [`libogc/card.c`](https://raw.githubusercontent.com/devkitPro/libogc/master/libogc/card.c)
