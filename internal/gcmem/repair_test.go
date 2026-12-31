package gcmem

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// repairCard makes a card on which the last edit inserted "new" in slot 2.
func repairCard(t *testing.T) (*Card, map[string]*GCI) {
	c, saves := newCard(t, 59), map[string]*GCI{}
	for i, name := range []string{"one", "two", "new"} {
		g := testGCI(name, i+2)
		insert(t, c, g, -1)
		saves[name] = g
	}
	return c, saves
}

func repair(t *testing.T, c *Card) RepairReport {
	t.Helper()
	r, err := c.Repair()
	if err != nil {
		t.Fatal(err)
	}
	if !r.Changed() {
		t.Error("nothing was repaired")
	}
	checkClean(t, c)
	return r
}

func TestRepairKeepsEverySave(t *testing.T) {
	for name, damage := range map[string]func(c *Card, dir, bat int){
		"header":           func(c *Card, dir, bat int) { c.Data[0x100] ^= 1 },
		"active directory": func(c *Card, dir, bat int) { c.block(1 + dir)[0x1FF0] ^= 1 },
		"older directory":  func(c *Card, dir, bat int) { clear(c.block(2 - dir)) },
		"active BAT":       func(c *Card, dir, bat int) { c.block(3 + bat)[0x1F00] ^= 1 },
		"older BAT":        func(c *Card, dir, bat int) { clear(c.block(4 - bat)) },
		"checksums of both directories": func(c *Card, dir, bat int) {
			c.block(1)[0x1FF0] ^= 1
			c.block(2)[0x1FF0] ^= 1
		},
		"checksums of both BATs": func(c *Card, dir, bat int) {
			c.block(3)[0] ^= 1
			c.block(4)[0] ^= 1
		},
		"chain of an older save": func(c *Card, dir, bat int) {
			b := c.block(3 + bat)
			put16(b, FirstBlock*2, 1)
			setBAT(b, be16(b, batCounter))
		},
		"stray block": func(c *Card, dir, bat int) {
			b := c.block(3 + bat)
			put16(b, 60*2, 0xFFFF)
			setBAT(b, be16(b, batCounter))
		},
	} {
		c, saves := repairCard(t)
		damage(c, c.ActiveDir(), c.ActiveBAT())
		r := repair(t, c)
		if len(r.Removed) > 0 {
			t.Errorf("%s: removed %v", name, r.Removed)
		}
		for i, n := range []string{"one", "two", "new"} {
			checkSame(t, c, i, saves[n])
		}
	}
}

// A name damaged in the newer directory is taken from the older one.
func TestRepairRestoresNames(t *testing.T) {
	c, saves := repairCard(t)
	c.block(1 + c.ActiveDir())[EntrySize+entryFilename] ^= 1
	repair(t, c)
	for i, n := range []string{"one", "two", "new"} {
		checkSame(t, c, i, saves[n])
	}
}

// The older BAT must not be used where the newer, damaged one is intact: it can
// lead to a save's previous blocks.
func TestRepairPrefersNewerBAT(t *testing.T) {
	c, _, _ := fragmented(t)
	saves, err := c.Saves()
	if err != nil {
		t.Fatal(err)
	}
	c.block(3 + c.ActiveBAT())[0x1F00] ^= 1
	repair(t, c)
	after, err := c.Saves()
	if err != nil || len(after) != len(saves) {
		t.Fatal(after, err)
	}
	for i, s := range saves {
		if !slices.Equal(s.Blocks, after[i].Blocks) {
			t.Errorf("slot %d: blocks %v became %v", s.Slot, s.Blocks, after[i].Blocks)
		}
	}
}

func TestRepairRemovesUnrecoverable(t *testing.T) {
	// The directory was written, but not the BAT.
	c, saves := repairCard(t)
	bat := c.ActiveBAT()
	copy(c.block(3+bat), c.block(4-bat))
	r := repair(t, c)
	if len(r.Removed) != 1 || !strings.Contains(r.Removed[0], "'new'") {
		t.Errorf("removed %v", r.Removed)
	}
	checkSame(t, c, 0, saves["one"])
	checkSame(t, c, 1, saves["two"])
}

func TestRepairRefuses(t *testing.T) {
	for name, damage := range map[string]func(c *Card){
		"both directories": func(c *Card) { clear(c.block(1)); clear(c.block(2)) },
		"both BATs":        func(c *Card) { clear(c.block(3)); clear(c.block(4)) },
		"incomplete file":  func(c *Card) { put16(c.Data, 0x22, 16); fixSum(c.Data[:headerSumOffset], c.Data[headerSumOffset:]) },
		"shared blocks": func(c *Card) {
			d := c.block(1 + c.ActiveDir())
			e := entryAt(d, 0)
			copy(e[entryFilename:], "copy")
			setEntry(d, 9, e)
			setDir(d, be16(d, dirCounter))
		},
	} {
		c, _ := repairCard(t)
		damage(c)
		before := bytes.Clone(c.Data)
		if _, err := c.Repair(); err == nil {
			t.Errorf("%s: repaired", name)
		}
		if !bytes.Equal(c.Data, before) {
			t.Errorf("%s: refused, but the card changed", name)
		}
	}
}

// Whatever the damage, Repair must either refuse and change nothing, or leave a
// healthy card and say so if a save is gone or not as it was.
func TestRepairRandomDamage(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	names := []string{"a", "b", "c", "d", "e", "f"}
	repaired, refused := 0, 0
	for n := range 1000 {
		c := newCard(t, 59)
		for range 3 + rng.IntN(10) {
			name := names[rng.IntN(len(names))]
			g := testGCI(name, 1+rng.IntN(6))
			for i := range g.Data {
				g.Data[i] = byte(n + i + rng.IntN(2))
			}
			if have := c.Find(&g.Entry); have >= 0 && rng.IntN(2) == 0 {
				if err := c.Delete(have); err != nil {
					t.Fatal(err)
				}
			} else if _, _, err := c.Insert(g, -1); err != nil {
				t.Fatal(err)
			}
		}
		want := map[string]*GCI{}
		saves, _ := c.Saves()
		for _, s := range saves {
			g, err := c.Export(s.Slot)
			if err != nil {
				t.Fatal(err)
			}
			want[g.Entry.Identity()] = g
		}

		for range 1 + rng.IntN(2) {
			i := rng.IntN(FirstBlock)
			b := c.block(i)
			switch rng.IntN(5) {
			case 0:
				b[rng.IntN(BlockSize)] ^= 1 << rng.IntN(8)
			case 1:
				b[rng.IntN(512)] ^= byte(1 + rng.IntN(255)) // where the entries are
			case 2:
				at := rng.IntN(BlockSize)
				clear(b[at:min(BlockSize, at+512)])
			case 3:
				clear(b)
			case 4:
				if i > 0 {
					copy(b, c.block((i-1)^1+1)) // an update that was never written
				}
			}
		}
		before := bytes.Clone(c.Data)
		r, err := c.Repair()
		if err != nil {
			refused++
			if !bytes.Equal(c.Data, before) {
				t.Fatalf("%d: refused (%v), but the card changed", n, err)
			}
			continue
		}
		if !r.Changed() {
			if !bytes.Equal(c.Data, before) {
				t.Fatalf("%d: changed the card without saying so", n)
			}
			continue
		}
		repaired++
		checkClean(t, c)
		if again, err := c.Repair(); err != nil || again.Changed() {
			t.Fatalf("%d: not stable: %v, %v", n, again, err)
		}
		said := len(r.Removed) > 0
		for _, s := range r.Repairs {
			said = said || strings.Contains(s, "undone") || strings.Contains(s, "previous version") || strings.Contains(s, "check th") ||
				strings.Contains(s, "or held a save")
		}
		for id, g := range want {
			slot := c.Find(&g.Entry)
			ok := slot >= 0
			if ok {
				got, err := c.Export(slot)
				ok = err == nil && bytes.Equal(got.Data, g.Data)
			}
			if !ok && !said {
				t.Fatalf("%d: %q is lost or changed, but the report says only %q", n, id, r.Repairs)
			}
		}
		if t.Failed() {
			t.Fatalf("%d: %q %q", n, r.Repairs, r.Removed)
		}
	}
	t.Logf("%d repaired, %d refused", repaired, refused)
}
