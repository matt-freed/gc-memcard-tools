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
	return e.Identity() == o.Identity()
}

// Identity returns a key that is equal for entries that identify the same save.
func (e *Entry) Identity() string { return string(e[:6]) + string(e.rawFilename()) }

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

// Equal reports whether two GCIs hold the same save with the same contents. It
// ignores what depends on the card that a save is on.
func (g *GCI) Equal(o *GCI) bool {
	a, b := g.Entry, o.Entry
	for _, e := range []*Entry{&a, &b} {
		e.normalize()
		put16(e[:], entryFirstBlock, 0)
	}
	return a == b && bytes.Equal(g.Data, o.Data)
}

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
