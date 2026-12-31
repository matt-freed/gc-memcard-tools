package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

var errCancelled = errors.New("cancelled")

const resignedNote = "This game locks saves to a memory card, so the save was re-signed for this one."

// checkWritable returns an error if a card is too damaged to modify.
func checkWritable(c *gcmem.Card) error {
	if r := c.Check(); len(r.Errors) > 0 {
		return &gcmem.DamagedError{Problems: r.Errors}
	}
	return nil
}

// replaceQuestion asks whether g may replace old, which is in slot on card c.
func replaceQuestion(c *gcmem.Card, slot int, old gcmem.Save, g *gcmem.GCI) string {
	name := old.Entry.Filename(c.ShiftJIS())
	if old.Entry.SameSave(&g.Entry) {
		return fmt.Sprintf("Slot %d already holds '%s', modified %s. Replace it with the one modified %s?", slot, name,
			old.Entry.Modified().Format(time.DateTime), g.Entry.Modified().Format(time.DateTime))
	}
	return fmt.Sprintf("Slot %d holds a different save, '%s' (%s). Replace it?", slot, name, old.Entry.GameCode())
}

// putSave inserts g into c, at slot or wherever it belongs if slot is -1. It
// asks before replacing a save, unless overwrite is set, and returns the name of
// the save that was replaced, if any. It returns errCancelled if the answer is no.
func putSave(ctx context.Context, c *gcmem.Card, g *gcmem.GCI, slot int, overwrite bool) (used int, replaced string, resigned bool, err error) {
	have := c.Find(&g.Entry)
	if slot < 0 {
		slot = have
	} else if have >= 0 && have != slot {
		return 0, "", false, fmt.Errorf("%w (use 'gcmem mv' to move it)", &gcmem.DuplicateError{Slot: have})
	}
	if slot >= 0 {
		if old, err := c.Save(slot); err == nil {
			if !overwrite && !confirm(ctx, replaceQuestion(c, slot, old, g)) {
				return 0, "", false, errCancelled
			}
			replaced = old.Entry.Filename(c.ShiftJIS())
		}
	}
	used, resigned, err = c.Insert(g, slot)
	if errors.Is(err, gcmem.ErrNoSpace) {
		free, _ := c.FreeBlocks()
		err = fmt.Errorf("%w (the save needs %d; the card has %d)", err, g.Entry.BlockCount(), free)
	}
	return used, replaced, resigned, err
}

func newCpCmd() *cobra.Command {
	var all, overwrite bool
	var slotStr string
	cmd := &cobra.Command{
		Use:   "cp [-s N] [-o] FROM SLOT TO\n  gcmem cp --all [-o] FROM TO",
		Short: "Copy saves to another card",
		Long: "Copy the save in SLOT of the card FROM to the card TO. The cards can have\n" +
			"different sizes. TO is modified in place; FROM is never changed.\n\n" +
			"The save goes to the first empty slot of TO, or to slot N with -s N. If TO\n" +
			"already has the same save (the same game, maker and file name), it is replaced\n" +
			"where it is. You are asked before any save is replaced, unless --overwrite is\n" +
			"given. A save that is already on TO with the same contents is left alone.\n\n" +
			"With --all, copy every save, in slot order. If you answer no to replacing a save,\n" +
			"TO keeps its own and the rest are still copied. If the saves don't all fit,\n" +
			"nothing is copied. Damaged saves are skipped and the command then fails.\n\n" +
			"Saves marked 'no copy' are copied too. F-Zero GX and Phantasy Star Online saves,\n" +
			"which are locked to a memory card, are re-signed for TO.",
		Args: args(func(cmd *cobra.Command, a []string) error {
			if all {
				return cobra.ExactArgs(2)(cmd, a)
			}
			return cobra.ExactArgs(3)(cmd, a)
		}),
		RunE: func(cmd *cobra.Command, a []string) error {
			toSlot := -1
			if cmd.Flags().Changed("slot") {
				if all {
					return usagef("--slot can't be used with --all")
				}
				var err error
				if toSlot, err = parseSlot(slotStr); err != nil {
					return err
				}
			}
			slot, toPath := -1, a[len(a)-1]
			if !all {
				var err error
				if slot, err = parseSlot(a[1]); err != nil {
					return err
				}
			}
			from, err := loadCard(a[0])
			if err != nil {
				return err
			}
			to, err := loadCard(toPath)
			if err != nil {
				return err
			}
			if x, err := os.Stat(a[0]); err == nil {
				if y, err := os.Stat(toPath); err == nil && os.SameFile(x, y) {
					return errors.New("FROM and TO are the same card (use 'gcmem mv' to move a save to another slot)")
				}
			}
			if err := checkWritable(to); err != nil {
				return fmt.Errorf("could not copy to '%s': %w", toPath, err)
			}
			warnProblems(from)
			if from.ShiftJIS() != to.ShiftJIS() {
				warnf("one card's text is Japanese (Shift JIS) and the other's is not, so titles may be garbled on '%s'", toPath)
			}
			if all {
				return copyAll(cmd.Context(), from, to, toPath, overwrite)
			}
			return copyOne(cmd.Context(), from, to, slot, toSlot, toPath, overwrite)
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&all, "all", "a", false, "copy every save")
	f.StringVarP(&slotStr, "slot", "s", "", "write to slot `N` of TO (0-126)")
	f.BoolVarP(&overwrite, "overwrite", "o", false, "replace saves without asking")
	return cmd
}

// sameAt reports whether slot of c holds exactly the save g.
func sameAt(c *gcmem.Card, slot int, g *gcmem.GCI) bool {
	have, err := c.Export(slot)
	return err == nil && have.Equal(g)
}

func copyOne(ctx context.Context, from, to *gcmem.Card, slot, toSlot int, toPath string, overwrite bool) error {
	if _, err := saveAt(from, slot); err != nil {
		return err
	}
	g, err := from.Export(slot)
	if err != nil {
		return fmt.Errorf("could not read slot %d: %w", slot, err)
	}
	return putOne(ctx, to, toPath, g, toSlot, copying, overwrite)
}

// putOne adds one save to the card at path, in slot or wherever it belongs if
// slot is -1, and writes the card. If the save is already there with the same
// contents, it does nothing.
func putOne(ctx context.Context, to *gcmem.Card, path string, g *gcmem.GCI, slot int, act action, overwrite bool) error {
	name := g.Entry.Filename(to.ShiftJIS())
	if have := to.Find(&g.Entry); have >= 0 && (slot < 0 || slot == have) && sameAt(to, have, g) {
		fmt.Fprintf(stdout, "'%s' is already in slot %d of '%s', with the same contents\n", name, have, path)
		return nil
	}
	used, replaced, resigned, err := putSave(ctx, to, g, slot, overwrite)
	if errors.Is(err, errCancelled) {
		return err
	}
	if err != nil {
		return fmt.Errorf("could not %s '%s' to '%s': %w", act.verb, name, path, err)
	}
	if err := saveCard(to, path); err != nil {
		return err
	}
	act.print(name, used, replaced, g, resigned)
	return nil
}

// action is the wording for a command that adds saves to a card.
type action struct{ verb, done, preposition string }

var (
	copying   = action{"copy", "copied", "to"}
	importing = action{"import", "imported", "in"}
)

func (a action) print(name string, slot int, replaced string, g *gcmem.GCI, resigned bool) {
	what := ""
	if replaced != "" {
		what = fmt.Sprintf(", replacing '%s'", replaced)
	}
	fmt.Fprintf(stdout, "%s '%s' %s slot %d (%s)%s\n", capitalize(a.done), name, a.preposition, slot,
		plural(g.Entry.BlockCount(), "block"), what)
	if resigned {
		fmt.Fprintln(stdout, resignedNote)
	}
}

func capitalize(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func copyAll(ctx context.Context, from, to *gcmem.Card, toPath string, overwrite bool) error {
	saves, skipped, err := allSaves(from)
	if err != nil {
		return err
	}
	var gcis []*gcmem.GCI
	seen := map[string]bool{}
	for _, s := range saves {
		if id := s.gci.Entry.Identity(); !seen[id] {
			seen[id] = true
			gcis = append(gcis, s.gci)
			continue
		}
		warnf("skipping slot %d '%s': the card holds this save twice", s.slot, s.gci.Entry.Filename(from.ShiftJIS()))
		skipped++
	}
	if err := putAll(ctx, to, toPath, gcis, copying, overwrite); err != nil {
		return err
	}
	if skipped > 0 {
		return fmt.Errorf("%s skipped", plural(skipped, "save"))
	}
	return nil
}

// putAll adds saves, which must all be different, to the card at path and writes
// it. It adds none of them if they don't all fit. Saves that the card already has
// with the same contents are left alone, and it asks about each of the others
// that it has, unless overwrite is set.
func putAll(ctx context.Context, to *gcmem.Card, path string, saves []*gcmem.GCI, act action, overwrite bool) error {
	// Decide what to add first, so that every question comes before any change.
	// Saves that replace a larger one go first, to make room for the others.
	var shrinking, rest []*gcmem.GCI
	need, same, kept := 0, 0, 0
	for _, g := range saves {
		growth := g.Entry.BlockCount()
		if have := to.Find(&g.Entry); have >= 0 {
			if sameAt(to, have, g) {
				same++
				continue
			}
			old, err := to.Save(have)
			if err != nil {
				return err
			}
			if !overwrite {
				yes, err := ask(ctx, replaceQuestion(to, have, old, g))
				if err != nil {
					return err
				}
				if !yes {
					kept++
					continue
				}
			}
			growth -= len(old.Blocks)
		}
		need += growth
		if growth <= 0 {
			shrinking = append(shrinking, g)
		} else {
			rest = append(rest, g)
		}
	}
	free, err := to.FreeBlocks()
	if err != nil {
		return err
	}
	if need > free {
		return fmt.Errorf("nothing %s: %w on '%s' (the saves need %d; the card has %d)", act.done, gcmem.ErrNoSpace, path, need, free)
	}

	var report []func()
	for _, g := range append(shrinking, rest...) {
		name := g.Entry.Filename(to.ShiftJIS())
		used, replaced, resigned, err := putSave(ctx, to, g, -1, true)
		if err != nil {
			return fmt.Errorf("nothing %s: could not %s '%s': %w", act.done, act.verb, name, err)
		}
		report = append(report, func() { act.print(name, used, replaced, g, resigned) })
	}
	if len(report) > 0 {
		if err := saveCard(to, path); err != nil {
			return err
		}
	}
	for _, print := range report {
		print()
	}
	fmt.Fprintf(stdout, "%s %s to '%s'", capitalize(act.done), plural(len(report), "save"), path)
	if same > 0 {
		fmt.Fprintf(stdout, "; %d already there with the same contents", same)
	}
	if kept > 0 {
		fmt.Fprintf(stdout, "; %d not replaced", kept)
	}
	fmt.Fprintln(stdout)
	return nil
}
