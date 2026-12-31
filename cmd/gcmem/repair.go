package main

import (
	"bytes"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func newRepairCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "repair [-y] CARD",
		Short: "Repair a damaged card",
		Long: "Repair the filesystem of a memory card image, in place:\n" +
			"  - a wrong header checksum is recalculated\n" +
			"  - a damaged copy of the directory or block allocation table is rewritten from\n" +
			"    the other one, keeping what is still readable in the damaged copy\n" +
			"  - a save whose blocks can't be followed is recovered from the older copies\n" +
			"  - a save that can't be recovered is removed\n" +
			"  - blocks marked used that belong to no save are freed\n\n" +
			"The repairs are listed and you are asked before anything changes. The original\n" +
			"file is first copied to CARD.bak, which must not exist yet.\n\n" +
			"Limitations:\n" +
			"  - Only the filesystem is checked. Corrupt data inside a save goes unnoticed,\n" +
			"    since only the game can check it.\n" +
			"  - Going back to an older copy can undo the last change made to the card.\n" +
			"  - Nothing is repaired if both copies of the directory are unreadable, if both\n" +
			"    copies of the block allocation table are and a save's blocks can't be found,\n" +
			"    if two saves share blocks, or if the file is incomplete.\n" +
			"  - Deleted saves can't be recovered.\n" +
			"  - A damaged card serial number can't be restored, so F-Zero GX and Phantasy Star\n" +
			"    Online may reject their saves.",
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, a []string) error {
			path := a[0]
			c, err := loadCard(path)
			if err != nil {
				return err
			}
			orig := bytes.Clone(c.Data)
			r, err := c.Repair()
			if err != nil {
				return fmt.Errorf("can't repair '%s': %w", path, err)
			}
			if !r.Changed() {
				fmt.Fprintf(stdout, "'%s' needs no repair (the data inside saves is not checked)\n", path)
				return nil
			}
			if len(r.Repairs) > 0 {
				fmt.Fprintf(stdout, "Repairs for '%s':\n", path)
			}
			for _, s := range r.Repairs {
				fmt.Fprintf(stdout, "  - %s\n", s)
			}
			if len(r.Removed) > 0 {
				fmt.Fprintf(stdout, "Saves on '%s' that will be LOST:\n", path)
				for _, s := range r.Removed {
					fmt.Fprintf(stdout, "  - %s\n", s)
				}
			}
			backup := path + ".bak"
			if err := checkNoBackup(backup); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "The original will be kept as '%s'.\n", backup)
			if !yes && !confirm(cmd.Context(), "Apply these repairs?") {
				return errCancelled
			}
			if err := writeBackup(path, backup, orig); err != nil {
				return err
			}
			if err := saveCard(c, path); err != nil {
				return err
			}
			saves, err := c.Saves()
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "Repaired '%s', which now holds %s\n", path, plural(len(saves), "save"))
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "don't ask for confirmation")
	return cmd
}

// suggestRepair ends a listing with a hint if 'gcmem repair' would help.
func suggestRepair(c *gcmem.Card, path string) {
	trial := &gcmem.Card{Data: bytes.Clone(c.Data)}
	r, err := trial.Repair()
	switch {
	case err != nil:
		fmt.Fprintf(stdout, "\nThis card can't be repaired: %v\n", err)
	case r.Changed():
		fmt.Fprintf(stdout, "\nTo see what can be repaired, run: gcmem repair %s\n", path)
	}
}

// checkNoBackup returns an error if the backup file already exists.
func checkNoBackup(backup string) error {
	if _, err := os.Lstat(backup); err == nil {
		return fmt.Errorf("backup file '%s' already exists; move it away first", backup)
	}
	return nil
}
