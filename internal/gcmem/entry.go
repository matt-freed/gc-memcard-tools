package gcmem

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
)

// EntrySize is the size of a directory entry, and of a GCI file's header.
const EntrySize = 0x40

// Offsets in a directory entry.
const (
	entryFilename   = 0x08
	entryModified   = 0x28
	entryImage      = 0x2C
	entryPerms      = 0x34
	entryCopies     = 0x35
	entryFirstBlock = 0x36
	entryBlockCount = 0x38
	entryComments   = 0x3C
)

// Entry is a directory entry, which describes one save.
type Entry [EntrySize]byte

var emptyEntry = Entry(bytes.Repeat([]byte{0xFF}, EntrySize))

func entryAt(dir []byte, slot int) Entry       { return Entry(dir[slot*EntrySize:]) }
func setEntry(dir []byte, slot int, e Entry)   { copy(dir[slot*EntrySize:], e[:]) }
func (e *Entry) Empty() bool                   { return string(e[:4]) == "\xff\xff\xff\xff" }
func (e *Entry) GameCode() string              { return codeString(e[:4]) }
func (e *Entry) MakerCode() string             { return codeString(e[4:6]) }
func (e *Entry) Modified() time.Time           { return fromGCTime(be32(e[:], entryModified)) }
func (e *Entry) CopyCount() int                { return int(e[entryCopies]) }
func (e *Entry) FirstBlock() int               { return be16(e[:], entryFirstBlock) }
func (e *Entry) BlockCount() int               { return be16(e[:], entryBlockCount) }
func (e *Entry) rawFilename() []byte           { return untilNUL(e[entryFilename:entryModified]) }
func (e *Entry) Filename(shiftJIS bool) string { return decodeText(e.rawFilename(), shiftJIS) }

// SameSave reports whether two entries identify the same save. A card can
// hold only one of them.
func (e *Entry) SameSave(o *Entry) bool {
	return bytes.Equal(e[:6], o[:6]) && bytes.Equal(e.rawFilename(), o.rawFilename())
}

// normalize zeroes whatever follows the end of the file name, which the
// console would otherwise treat as part of it.
func (e *Entry) normalize() { clear(e[entryFilename+len(e.rawFilename()) : entryModified]) }

// Permissions describes the entry's permission bits.
func (e *Entry) Permissions() string {
	var p []string
	for _, b := range []struct {
		mask byte
		name string
	}{{4, "public"}, {8, "no copy"}, {16, "no move"}} {
		if e[entryPerms]&b.mask != 0 {
			p = append(p, b.name)
		}
	}
	if len(p) == 0 {
		return "none set"
	}
	return strings.Join(p, ", ")
}

// Comments returns the two lines of text that the console shows for a save,
// taken from its data. They are empty if the save has none.
func (e *Entry) Comments(data []byte, shiftJIS bool) (title, detail string) {
	off := int64(be32(e[:], entryComments))
	if off+64 > int64(len(data)) {
		return "", ""
	}
	c := data[off : off+64]
	return strings.TrimSpace(decodeText(untilNUL(c[:32]), shiftJIS)),
		strings.TrimSpace(decodeText(untilNUL(c[32:]), shiftJIS))
}

// images returns the size of the save's pictures, which are stored together, and
// describes them.
func (e *Entry) images() (size int, desc string) {
	var parts []string
	switch e[7] & 3 {
	case 1:
		size += 96*32 + 512
		parts = append(parts, "banner")
	case 2:
		size += 96 * 32 * 2
		parts = append(parts, "banner")
	}
	formats, speeds := be16(e[:], 0x30), be16(e[:], 0x32)
	icons, sharedPalette := 0, false
	if formats&3 != 0 { // without a first frame there is no icon
		for ; speeds&3 != 0; formats, speeds = formats>>2, speeds>>2 {
			icons++
			switch formats & 3 {
			case 0: // takes up time in the animation, but has no picture
				icons--
			case 1:
				size += 32 * 32
				sharedPalette = true
			case 2:
				size += 32 * 32 * 2
			case 3:
				size += 32*32 + 512
			}
		}
	}
	if sharedPalette {
		size += 512
	}
	switch {
	case icons == 1:
		parts = append(parts, "1 icon frame")
	case icons > 1:
		parts = append(parts, fmt.Sprintf("%d icon frames", icons))
	}
	if len(parts) == 0 {
		return 0, "no pictures"
	}
	return size, fmt.Sprintf("%s (%d bytes)", strings.Join(parts, " and "), size)
}

// ExportName is the name that Dolphin gives the save's GCI file, such as
// "01-GMSE-super_mario_sunshine.gci".
func (e *Entry) ExportName(shiftJIS bool) string {
	name := decodeRaw(e[4:6], false) + "-" + decodeRaw(e[:4], false) + "-" + decodeRaw(e.rawFilename(), shiftJIS) + ".gci"
	name = strings.ReplaceAll(name, "__", "__5f____5f__")
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`"*/:<>?\|`, r) {
			fmt.Fprintf(&b, "__%02x__", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// GCI is a save in a file of its own.
type GCI struct {
	Entry Entry
	Data  []byte
}

// ParseGCI reads a GCI file.
func ParseGCI(b []byte) (*GCI, error) {
	switch {
	case bytes.HasPrefix(b, []byte("GCSAVE")):
		return nil, errors.New("this is a GameShark .gcs file, which is not supported")
	case bytes.HasPrefix(b, []byte("DATELGC_SAVE")):
		return nil, errors.New("this is a MaxDrive .sav file, which is not supported")
	case len(b) < EntrySize+BlockSize || len(b)%BlockSize != EntrySize:
		return nil, errors.New("not a GCI file (its size is not 64 bytes plus a number of 8 KiB blocks)")
	}
	g := &GCI{Entry(b), b[EntrySize:]}
	if g.Entry.Empty() {
		return nil, errors.New("not a GCI file (it has no game code)")
	}
	if n := len(g.Data) / BlockSize; g.Entry.BlockCount() != n {
		return nil, fmt.Errorf("damaged GCI file: its header gives %d blocks, but it holds %d", g.Entry.BlockCount(), n)
	}
	return g, nil
}

// Bytes returns the GCI as a file.
func (g *GCI) Bytes() []byte { return append(g.Entry[:len(g.Entry):len(g.Entry)], g.Data...) }

// ShiftJIS guesses whether the save's text is Shift JIS. GCI files don't say,
// but Japanese games have codes ending in J.
func (g *GCI) ShiftJIS() bool { return g.Entry[3] == 'J' }

// GameCube times count seconds from 2000 in local time, with no time zone.
// Times here use UTC to stand for that local time.
var gcEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

func fromGCTime(s uint32) time.Time { return gcEpoch.Add(time.Duration(s) * time.Second) }

func toGCTime(t time.Time) uint32 {
	_, zone := t.Zone()
	return uint32(t.Unix() + int64(zone) - gcEpoch.Unix())
}

func untilNUL(b []byte) []byte {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return b[:i]
	}
	return b
}

func decodeRaw(b []byte, shiftJIS bool) string {
	var out []byte
	var err error
	if shiftJIS {
		out, err = japanese.ShiftJIS.NewDecoder().Bytes(b)
	} else {
		out, err = charmap.Windows1252.NewDecoder().Bytes(b)
	}
	if err != nil {
		return fmt.Sprintf("%x", b)
	}
	return string(out)
}

// decodeText decodes text for display. Unprintable characters become dots,
// so that a file can't send control codes to the terminal.
func decodeText(b []byte, shiftJIS bool) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) || r == '\u3000' { // the ideographic space
			return r
		}
		return '.'
	}, decodeRaw(b, shiftJIS))
}

// codeString formats a game or maker code: as text if it is printable ASCII,
// else in hex.
func codeString(b []byte) string {
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return fmt.Sprintf("%x", b)
		}
	}
	return string(b)
}
