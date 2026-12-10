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

func TestTruncate(t *testing.T) {
	tests := []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"deleting files", 8, "deletin…"},
		{"ветка-длинная", 6, "ветка…"},
		{"x", 0, ""},
	}
	for _, tt := range tests {
		if got := truncate(tt.in, tt.n); got != tt.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
	}
}
