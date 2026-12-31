// Package gcmem reads, writes and edits raw GameCube memory card images and
// the GCI files that hold single saves. The formats are described in memory-card-format.md.
package gcmem

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	// BlockSize is the unit of allocation on a card.
	BlockSize = 0x2000
	// NumSlots is the number of directory entries on a card.
	NumSlots = 127
	// FirstBlock is the first block that holds save data.
	FirstBlock = 5

	blocksPerMbit = 16

	headerSumOffset = 0x1FC
	dirCounter      = 0x1FFA
	dirSumOffset    = 0x1FFC
	batCounter      = 4
	batFree         = 6
	batLast         = 8

	endOfChain = 0xFFFF
)

// UserBlockSizes are the valid card capacities, in user blocks.
var UserBlockSizes = []int{59, 123, 251, 507, 1019, 2043}

var (
	ErrBadSlot    = fmt.Errorf("slot out of range (0-%d)", NumSlots-1)
	ErrSlotEmpty  = errors.New("the slot is empty")
	ErrNoDir      = errors.New("neither directory copy is valid")
	ErrNoBAT      = errors.New("neither block allocation table copy is valid")
	ErrBadChain   = errors.New("broken block chain")
	ErrNoSpace    = errors.New("not enough free blocks")
	ErrNoFreeSlot = errors.New("no free slot")
	ErrBadSize    = errors.New("not a raw memory card image (its size matches no memory card)")
)

// DamagedError is returned when an edit is refused because the card is
// damaged.
type DamagedError struct{ Problems []string }

func (e *DamagedError) Error() string {
	s := "the card is damaged, so it can be read but not modified"
	for _, p := range e.Problems {
		s += "\n  " + p
	}
	return s + "\n'gcmem repair' may be able to fix it"
}

// DuplicateError is returned when a card already holds a save in another
// slot.
type DuplicateError struct{ Slot int }

func (e *DuplicateError) Error() string {
	return fmt.Sprintf("the card already has this save, in slot %d", e.Slot)
}

// Card is a raw memory card image.
type Card struct{ Data []byte }

// Decode returns the card held in b, which it takes over. Only the size is
// checked; see Check for the contents.
func Decode(b []byte) (*Card, error) {
	for _, n := range UserBlockSizes {
		if len(b) == (n+FirstBlock)*BlockSize {
			return &Card{b}, nil
		}
	}
	return nil, ErrBadSize
}

// LoadFile reads a card image.
func LoadFile(path string) (*Card, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Decode(b)
}

// SaveFile writes the card to path. The file is replaced atomically, so a
// failed write never leaves a truncated image behind.
func (c *Card) SaveFile(path string) error {
	// Replace the file a symlink points to, not the link itself.
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(c.Data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		perm = fi.Mode().Perm()
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// New returns an empty, formatted card with the given number of user blocks.
func New(userBlocks int, shiftJIS bool, now time.Time) (*Card, error) {
	if !slices.Contains(UserBlockSizes, userBlocks) {
		return nil, fmt.Errorf("invalid card size %d (sizes: %v)", userBlocks, UserBlockSizes)
	}
	total := userBlocks + FirstBlock
	c := &Card{bytes.Repeat([]byte{0xFF}, total*BlockSize)}

	h := c.block(0)
	clear(h[:0x26])
	formatTime := uint64(toGCTime(now))
	copy(h, serialFor([12]byte{}, formatTime))
	put64(h, 0x0C, formatTime)
	put16(h, 0x22, total/blocksPerMbit)
	if shiftJIS {
		put16(h, 0x24, 1)
	}
	fixSum(h[:headerSumOffset], h[headerSumOffset:])

	for i := range 2 {
		// Both copies start at 0, as on cards made by Dolphin.
		setDir(c.block(1+i), 0)
		b := c.block(3 + i)
		clear(b)
		put16(b, batFree, userBlocks)
		put16(b, batLast, FirstBlock-1)
		setBAT(b, 0)
	}
	return c, nil
}

// serialFor derives the serial in a card's header from the card's flash ID
// and format time.
func serialFor(flashID [12]byte, formatTime uint64) []byte {
	out := make([]byte, 12)
	r := formatTime
	next := func() { r = (r*0x41C64E6D + 0x3039) >> 16 }
	for i := range out {
		next()
		out[i] = flashID[i] + byte(r)
		next()
		r &= 0x7FFF
	}
	return out
}

// TotalBlocks is the card's size in blocks, including the 5 system blocks.
func (c *Card) TotalBlocks() int { return len(c.Data) / BlockSize }

// UserBlocks is the number of blocks that can hold saves.
func (c *Card) UserBlocks() int { return c.TotalBlocks() - FirstBlock }

// ShiftJIS reports whether the card's text is Shift JIS, not Windows-1252.
func (c *Card) ShiftJIS() bool { return be16(c.Data, 0x24) != 0 && c.headerValid() }

func (c *Card) block(n int) []byte { return c.Data[n*BlockSize : (n+1)*BlockSize] }

func be16(b []byte, off int) int        { return int(binary.BigEndian.Uint16(b[off:])) }
func be32(b []byte, off int) uint32     { return binary.BigEndian.Uint32(b[off:]) }
func put16(b []byte, off, v int)        { binary.BigEndian.PutUint16(b[off:], uint16(v)) }
func put32(b []byte, off int, v uint32) { binary.BigEndian.PutUint32(b[off:], v) }
func put64(b []byte, off int, v uint64) { binary.BigEndian.PutUint64(b[off:], v) }

// checksums returns the pair of sums that protect the header, directories and
// BATs.
func checksums(b []byte) (sum, inv uint16) {
	for i := 0; i < len(b); i += 2 {
		w := binary.BigEndian.Uint16(b[i:])
		sum += w
		inv += ^w
	}
	if sum == 0xFFFF {
		sum = 0
	}
	if inv == 0xFFFF {
		inv = 0
	}
	return sum, inv
}

func fixSum(data, dst []byte) {
	sum, inv := checksums(data)
	put16(dst, 0, int(sum))
	put16(dst, 2, int(inv))
}

func sumOK(data, stored []byte) bool {
	sum, inv := checksums(data)
	return be16(stored, 0) == int(sum) && be16(stored, 2) == int(inv)
}

// setDir sets a directory block's update counter and checksums.
func setDir(d []byte, counter int) {
	put16(d, dirCounter, counter)
	fixSum(d[:dirSumOffset], d[dirSumOffset:])
}

// setBAT sets a BAT block's update counter and checksums.
func setBAT(b []byte, counter int) {
	put16(b, batCounter, counter)
	fixSum(b[4:], b)
}

func (c *Card) headerValid() bool {
	h := c.block(0)
	return sumOK(h[:headerSumOffset], h[headerSumOffset:])
}

func (c *Card) dirValid(i int) bool {
	d := c.block(1 + i)
	return sumOK(d[:dirSumOffset], d[dirSumOffset:])
}

func (c *Card) batValid(i int) bool {
	b := c.block(3 + i)
	return sumOK(b[4:], b) && be16(b, batFree) == c.countFree(b)
}

func (c *Card) countFree(bat []byte) int {
	n := 0
	for b := FirstBlock; b < c.TotalBlocks(); b++ {
		if be16(bat, b*2) == 0 {
			n++
		}
	}
	return n
}

// pick chooses between two copies as the console does: the valid one with the
// higher signed counter. It returns -1 if neither is valid.
func pick(valid func(int) bool, counter func(int) int16) int {
	v0, v1 := valid(0), valid(1)
	switch {
	case v0 && v1:
		if counter(0) >= counter(1) {
			return 0
		}
		return 1
	case v0:
		return 0
	case v1:
		return 1
	}
	return -1
}

// ActiveDir returns which directory copy (0 or 1) is in use, or -1.
func (c *Card) ActiveDir() int {
	return pick(c.dirValid, func(i int) int16 { return int16(be16(c.block(1+i), dirCounter)) })
}

// ActiveBAT returns which BAT copy (0 or 1) is in use, or -1.
func (c *Card) ActiveBAT() int {
	return pick(c.batValid, func(i int) int16 { return int16(be16(c.block(3+i), batCounter)) })
}

// FreeBlocks returns the number of free blocks.
func (c *Card) FreeBlocks() (int, error) {
	i := c.ActiveBAT()
	if i < 0 {
		return 0, ErrNoBAT
	}
	return be16(c.block(3+i), batFree), nil
}

// chain follows a save's blocks in bat.
func (c *Card) chain(bat []byte, e *Entry) ([]int, error) {
	count := e.BlockCount()
	if count == 0 || count > c.UserBlocks() {
		return nil, ErrBadChain
	}
	blocks := make([]int, 0, count)
	n := e.FirstBlock()
	for range count {
		if n < FirstBlock || n >= c.TotalBlocks() {
			return nil, ErrBadChain
		}
		blocks = append(blocks, n)
		n = be16(bat, n*2)
	}
	if n != endOfChain {
		return nil, ErrBadChain
	}
	return blocks, nil
}

// Save is a save on a card.
type Save struct {
	Slot   int
	Entry  Entry
	Blocks []int // the blocks holding its data, in order
	Err    error // why Blocks can't be found, if so
}

// Saves returns the saves on the card, in slot order.
func (c *Card) Saves() ([]Save, error) {
	di := c.ActiveDir()
	if di < 0 {
		return nil, ErrNoDir
	}
	bi := c.ActiveBAT()
	var out []Save
	for slot := range NumSlots {
		s := Save{Slot: slot, Entry: entryAt(c.block(1+di), slot)}
		if s.Entry.Empty() {
			continue
		}
		if bi < 0 {
			s.Err = ErrNoBAT
		} else {
			s.Blocks, s.Err = c.chain(c.block(3+bi), &s.Entry)
		}
		out = append(out, s)
	}
	return out, nil
}

// Save returns the save in slot, or ErrSlotEmpty. A save whose data can't be
// found is returned with its Err set.
func (c *Card) Save(slot int) (Save, error) {
	if slot < 0 || slot >= NumSlots {
		return Save{}, ErrBadSlot
	}
	saves, err := c.Saves()
	if err != nil {
		return Save{}, err
	}
	for _, s := range saves {
		if s.Slot == slot {
			return s, nil
		}
	}
	return Save{}, ErrSlotEmpty
}

// Find returns the slot of the save with the same identity as e, or -1.
func (c *Card) Find(e *Entry) int {
	saves, _ := c.Saves()
	for _, s := range saves {
		if s.Entry.SameSave(e) {
			return s.Slot
		}
	}
	return -1
}

// SaveData returns a copy of a save's data.
func (c *Card) SaveData(s Save) ([]byte, error) {
	if s.Err != nil {
		return nil, s.Err
	}
	data := make([]byte, 0, len(s.Blocks)*BlockSize)
	for _, b := range s.Blocks {
		data = append(data, c.block(b)...)
	}
	return data, nil
}

// Export returns the save in slot as a GCI. The directory entry is copied
// unchanged.
func (c *Card) Export(slot int) (*GCI, error) {
	s, err := c.Save(slot)
	if err != nil {
		return nil, err
	}
	data, err := c.SaveData(s)
	if err != nil {
		return nil, err
	}
	return &GCI{s.Entry, data}, nil
}

// Report lists what is wrong with a card's filesystem.
type Report struct {
	Errors   []string // damage: the card must not be modified
	Warnings []string // oddities that do no harm
}

// Check validates the card's filesystem. Save data has no checksum that a
// memory card knows about, so it is not checked.
func (c *Card) Check() Report {
	var r Report
	bad := func(f string, a ...any) { r.Errors = append(r.Errors, fmt.Sprintf(f, a...)) }
	warn := func(f string, a ...any) { r.Warnings = append(r.Warnings, fmt.Sprintf(f, a...)) }

	if !c.headerValid() {
		bad("the header's checksums are wrong")
	} else if mbit := be16(c.Data, 0x22); mbit*blocksPerMbit != c.TotalBlocks() {
		bad("the header gives the size as %d Mbit, but the file holds %d Mbit", mbit, c.TotalBlocks()/blocksPerMbit)
	}

	var invalid []string
	for i := range 2 {
		if !c.dirValid(i) {
			invalid = append(invalid, fmt.Sprintf("directory copy %d is damaged", i))
		}
	}
	for i := range 2 {
		if !c.batValid(i) {
			invalid = append(invalid, fmt.Sprintf("block allocation table copy %d is damaged", i))
		}
	}
	// The console recovers from one bad copy, but not from two.
	if len(invalid) == 1 {
		warn("%s; the other copy is used", invalid[0])
	} else {
		r.Errors = append(r.Errors, invalid...)
	}

	saves, err := c.Saves()
	bi := c.ActiveBAT()
	if err != nil || bi < 0 {
		return r
	}
	owner := map[int]int{}
	for i, s := range saves {
		if s.Err != nil {
			bad("the save in slot %d has a %v", s.Slot, s.Err)
		}
		shared := map[int]bool{}
		for _, b := range s.Blocks {
			if o, ok := owner[b]; ok {
				if !shared[o] {
					bad("the saves in slots %d and %d share blocks", o, s.Slot)
				}
				shared[o] = true
			} else {
				owner[b] = s.Slot
			}
		}
		for _, o := range saves[:i] {
			if o.Entry.SameSave(&s.Entry) {
				warn("slots %d and %d hold the same save", o.Slot, s.Slot)
			}
		}
	}
	bat := c.block(3 + bi)
	orphans := 0
	for b := FirstBlock; b < c.TotalBlocks(); b++ {
		if _, ok := owner[b]; !ok && be16(bat, b*2) != 0 {
			orphans++
		}
	}
	if orphans > 0 {
		warn("%d blocks are marked used but belong to no readable save", orphans)
	}
	for b := c.TotalBlocks(); b < BlockSize/2; b++ {
		if be16(bat, b*2) != 0 {
			warn("the block allocation table has entries beyond the end of the card")
			break
		}
	}
	return r
}
