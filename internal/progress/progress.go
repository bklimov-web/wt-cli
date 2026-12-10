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

	"github.com/charmbracelet/x/term"
)

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const interval = 80 * time.Millisecond

// Run calls fn while showing label as a status line on w and returns fn's
// error. On a terminal the line animates a spinner and, once fn returns, is
// replaced by "✓ label" or "✗ label", so a finished step stays visible.
// Elsewhere it prints "wt: label..." once up front. fn must not write to
// the terminal itself; return its output in the error instead.
//
// The animated line is cut to the terminal's width: "\r" only rewinds the
// last row, so a line that wrapped would leave a stale copy on every frame.
func Run(w io.Writer, label string, fn func() error) error {
	f, ok := w.(*os.File)
	if !ok || !term.IsTerminal(f.Fd()) {
		fmt.Fprintf(w, "wt: %s...\n", label)
		return fn()
	}
	width, _, err := term.GetSize(f.Fd())
	if err != nil || width <= 0 {
		width = 80
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for i := 0; ; i++ {
			line := fmt.Sprintf("wt: %s %s...", frames[i%len(frames)], label)
			fmt.Fprintf(w, "\r\033[K%s", truncate(line, width-1))
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	}()

	err = fn()
	close(done)
	wg.Wait()

	mark := "✓"
	if err != nil {
		mark = "✗"
	}
	fmt.Fprintf(w, "\r\033[Kwt: %s %s\n", mark, label)
	return err
}

// truncate cuts s to at most n runes, ending it with "…" if it was cut.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}
