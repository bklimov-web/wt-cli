package progress

import (
	"bytes"
	"errors"
	"testing"
)

func TestRun_NonTerminalPrintsLabelAndReturnsError(t *testing.T) {
	var buf bytes.Buffer
	want := errors.New("boom")

	called := false
	err := Run(&buf, "deleting files", func() error {
		called = true
		return want
	})

	if !called {
		t.Fatal("fn was not called")
	}
	if !errors.Is(err, want) {
		t.Fatalf("Run() error = %v, want %v", err, want)
	}
	if got := buf.String(); got != "wt: deleting files...\n" {
		t.Fatalf("output = %q", got)
	}
}
