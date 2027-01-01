package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

const iconRows = 16 // of text, for an icon's 32 rows of pixels

// canAnimate says whether the icon can be played in a terminal of this height,
// or 0 if stdout isn't one. It warns if only the height is in the way.
func canAnimate(m *gcmem.Images, height int) bool {
	if height == 0 || len(distinctFrames(m)) < 2 {
		return false
	}
	if height <= iconRows {
		// The cursor can't go back to rows that have scrolled away.
		warnf("the terminal is too short to play the icon (%d rows; it needs %d)", height, iconRows+1)
		return false
	}
	return true
}

// animate prints the banner and plays the icon until a key is pressed, then
// leaves its first frame.
func animate(ctx context.Context, m *gcmem.Images, width int) error {
	// A terminal left in raw mode is hard to use, so also end properly when
	// killed.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer stop()

	printPictures(&gcmem.Images{Banner: m.Banner, Icon: m.Icon[:1]}, width)
	order := m.Playback()
	frames := make([]string, len(order))
	for i, f := range order {
		frames[i] = redraw(halfBlocks(cropWidth(f.Image, width)))
	}

	hint := "Press Ctrl-C to stop"
	key := make(chan struct{})
	if in := int(os.Stdin.Fd()); term.IsTerminal(in) {
		// In raw mode, keys arrive at once and aren't shown, Ctrl-C included.
		old, err := term.MakeRaw(in)
		if err != nil {
			return fmt.Errorf("could not read keys: %w", err)
		}
		defer term.Restore(in, old)
		hint = "Press any key to stop"
		go func() {
			os.Stdin.Read(make([]byte, 64)) // some keys send several bytes
			close(key)
		}()
	}
	// A hint that wrapped would move the icon.
	hint = hint[:min(len(hint), max(0, width-1))]
	const hideCursor, showCursor, clearLine = "\x1b[?25l", "\x1b[?25h", "\r\x1b[K"
	fmt.Fprint(stdout, hideCursor+hint+"\r")
	defer func() { fmt.Fprint(stdout, frames[0]+clearLine+showCursor) }()

	next := time.Now()
	for i := 0; ; i = (i + 1) % len(frames) {
		if _, err := fmt.Fprint(stdout, frames[i]); err != nil {
			return err
		}
		next = next.Add(time.Duration(order[i].Ticks) * time.Second / 60)
		select {
		case <-time.After(time.Until(next)):
		case <-key:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// redraw returns what draws lines over those just above the cursor, which must
// be at the start of its line and ends up there again.
func redraw(lines []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\x1b[%dA", len(lines))
	for _, line := range lines {
		// Raw mode needs the carriage return.
		fmt.Fprintf(&b, "%s\r\n", line)
	}
	return b.String()
}
