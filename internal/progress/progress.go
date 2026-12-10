// Package progress shows what a long-running step is doing: an animated
// spinner next to the step's label while it runs on a terminal, and a plain
// "label..." line otherwise (pipes, CI, tests).
package progress

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const interval = 80 * time.Millisecond

// Run calls fn while showing label as a status line on w and returns fn's
// error. On a terminal the line animates a spinner and, once fn returns, is
// replaced by "✓ label" or "✗ label", so a finished step stays visible.
// Elsewhere it prints "wt: label..." once up front. fn must not write to
// the terminal itself; return its output in the error instead.
func Run(w io.Writer, label string, fn func() error) error {
	if !isTerminal(w) {
		fmt.Fprintf(w, "wt: %s...\n", label)
		return fn()
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for i := 0; ; i++ {
			fmt.Fprintf(w, "\r\033[Kwt: %s %s...", frames[i%len(frames)], label)
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	}()

	err := fn()
	close(done)
	wg.Wait()

	mark := "✓"
	if err != nil {
		mark = "✗"
	}
	fmt.Fprintf(w, "\r\033[Kwt: %s %s\n", mark, label)
	return err
}

// isTerminal reports whether w is a character device such as a TTY.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
