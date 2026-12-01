package cmd

import (
	"path/filepath"
	"testing"

	"github.com/afterdarksys/adpm/internal/state"
)

func TestStateDBPrecedence(t *testing.T) {
	t.Setenv("ADPM_DB", filepath.Join(t.TempDir(), "environment"))
	want := filepath.Join(t.TempDir(), "flag")
	got, err := state.DatabasePath(want)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("stateDB() = %q, want %q", got, want)
	}
}

func TestStateDBUsesEnvironment(t *testing.T) {
	want := filepath.Join(t.TempDir(), "state")
	t.Setenv("ADPM_DB", want)
	got, err := state.DatabasePath("")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("stateDB() = %q, want %q", got, want)
	}
}
