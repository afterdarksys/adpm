package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/rpmsync"
)

func TestRPMCommandsTrackNativeTransactions(t *testing.T) {
	bin, db := t.TempDir(), t.TempDir()
	metadata := filepath.Join(t.TempDir(), "rpm-metadata")
	first := "P\tapp\t0\t1\t1\tx86_64\t100\t8\n"
	if err := os.WriteFile(metadata, []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	for name, script := range map[string]string{
		"rpm": "#!/bin/sh\n/bin/cat \"$ADPM_TEST_RPM_METADATA\"\n",
		"dnf": "#!/bin/sh\nprintf 'P\\tapp\\t0\\t2\\t1\\tx86_64\\t200\\t8\\n' > \"$ADPM_TEST_RPM_METADATA\"\nexit \"${ADPM_TEST_DNF_EXIT:-0}\"\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("ADPM_TEST_RPM_METADATA", metadata)
	execute := func(args ...string) (*rpmsync.Snapshot, error) {
		command := newRPMCommand()
		command.SilenceUsage, command.SilenceErrors = true, true
		var output, stderr bytes.Buffer
		command.SetOut(&output)
		command.SetErr(&stderr)
		command.SetArgs(append([]string{"--db", db, "--json"}, args...))
		err := command.Execute()
		if output.Len() == 0 {
			return nil, err
		}
		var s rpmsync.Snapshot
		if parseErr := json.Unmarshal(output.Bytes(), &s); parseErr != nil {
			t.Fatalf("invalid JSON output: %s: %v", &output, parseErr)
		}
		return &s, err
	}
	s, err := execute("sync")
	if err != nil || !s.Initial || len(s.Packages) != 1 {
		t.Fatalf("sync: %+v %v", s, err)
	}
	s, err = execute("upgrade", "app", "--yes")
	if err != nil || len(s.Changes) != 1 || s.Changes[0].Kind != "changed" || s.Packages[0].Version != "2" {
		t.Fatalf("upgrade: %+v %v", s, err)
	}
	if err := os.WriteFile(metadata, []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADPM_TEST_DNF_EXIT", "1")
	s, err = execute("upgrade", "app")
	if err == nil || s == nil || s.Packages[0].Version != "2" {
		t.Fatalf("partial native failure must still sync: %+v %v", s, err)
	}
	s, err = execute("status")
	if err != nil || s.Packages[0].Version != "2" {
		t.Fatalf("status: %+v %v", s, err)
	}
	if _, err := os.Stat(filepath.Join(db, "installed")); !os.IsNotExist(err) {
		t.Fatal("RPM state leaked into ADPM ownership ledger")
	}
	_, err = execute("install", "--", "--bad-option")
	if err == nil || !strings.Contains(err.Error(), "cannot start") {
		t.Fatal("accepted package option injection", err)
	}
}
