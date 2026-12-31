package main

// Terminal helpers

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/matt-freed/gc-memcard-tools/internal/gcmem"
)

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// stdout is where commands print their output. It is buffered unless it is a
// terminal; flushStdout must run before exiting.
var stdout = newStdout()

func newStdout() *bufio.Writer {
	if isTerminal(os.Stdout) {
		return bufio.NewWriterSize(os.Stdout, 1) // effectively unbuffered
	}
	return bufio.NewWriter(os.Stdout)
}

func flushStdout() { stdout.Flush() }

func warnf(format string, a ...any) {
	flushStdout() // keep the order when both go to the same place
	fmt.Fprintf(os.Stderr, "Warning: "+format+"\n", a...)
}

// confirm asks a yes/no question on stderr; the default is no. It returns
// false if ctx is cancelled (Ctrl-C) while waiting for an answer.
func confirm(ctx context.Context, question string) bool {
	flushStdout()
	fmt.Fprintf(os.Stderr, "%s [y/N] ", question)
	answer := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		answer <- line
	}()
	select {
	case line := <-answer:
		return strings.HasPrefix(line, "y") || strings.HasPrefix(line, "Y")
	case <-ctx.Done():
		fmt.Fprintln(os.Stderr)
		return false
	}
}

func parseSlot(s string) (int, error) {
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v >= gcmem.NumSlots {
		return 0, usagef("invalid slot '%s' (expected 0-%d)", s, gcmem.NumSlots-1)
	}
	return v, nil
}
