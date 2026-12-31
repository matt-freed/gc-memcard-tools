package gcmem

import (
	"bytes"
	"encoding/hex"
	"io"
	"slices"
)

// HexdumpAt writes data to w as rows of 32 bytes in groups of 8, each with its
// offset, counted from base, and its printable ASCII characters between bars.
// Rows that repeat the one before are replaced by a single "*", except that the
// last row is always shown.
func HexdumpAt(w io.Writer, data []byte, base int) error {
	const (
		perRow   = 32
		group    = 8
		hexStart = 8
		// Three columns a byte, and one more after each group.
		textStart = hexStart + perRow*3 + perRow/group
	)
	var prev []byte
	starred := false
	for row := range slices.Chunk(data, perRow) {
		data = data[len(row):]
		if bytes.Equal(row, prev) && len(data) > 0 {
			if !starred {
				if _, err := io.WriteString(w, "*\n"); err != nil {
					return err
				}
				starred = true
			}
			base += len(row)
			continue
		}
		prev, starred = row, false
		line := slices.Repeat([]byte{' '}, textStart)
		off := []byte{byte(base >> 16), byte(base >> 8), byte(base)}
		hex.Encode(line, off)
		line[6] = ':'
		line = append(line, '|')
		for i, b := range row {
			hex.Encode(line[hexStart+i*3+i/group:], []byte{b})
			if b < ' ' || b > '~' {
				b = '.'
			}
			line = append(line, b)
		}
		if _, err := w.Write(append(line, '|', '\n')); err != nil {
			return err
		}
		base += len(row)
	}
	return nil
}
