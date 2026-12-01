package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDoctorFreshSetupDoesNotCreateState(t *testing.T) {
	root := t.TempDir()
	db, prefix := filepath.Join(root, "db"), filepath.Join(root, "prefix")
	checks := collectDoctorChecks(db, prefix, "darwin", func(string) (string, error) { return "", exec.ErrNotFound })
	found := map[string]bool{}
	for _, check := range checks {
		if check.Status == "error" {
			t.Fatalf("fresh setup: %+v", check)
		}
		found[check.Name] = true
	}
	for _, name := range []string{"tool:otool", "tool:install_name_tool"} {
		if !found[name] {
			t.Fatalf("missing %s", name)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("doctor changed state: %v %v", entries, err)
	}
}

func TestDoctorReportsBrokenStateAndPendingTransaction(t *testing.T) {
	db := t.TempDir()
	for _, dir := range []string{"installed", "transaction"} {
		if err := os.Mkdir(filepath.Join(db, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"installed/demo.json", "owners.json", "transaction/journal.json"} {
		if err := os.WriteFile(filepath.Join(db, file), []byte("broken"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checks := collectDoctorChecks(db, t.TempDir(), "linux", func(name string) (string, error) { return "/usr/bin/" + name, nil })
	failed := map[string]bool{}
	for _, check := range checks {
		if check.Status == "error" {
			failed[check.Name] = true
		}
	}
	for _, name := range []string{"installed", "ownership", "transaction"} {
		if !failed[name] {
			t.Fatalf("missing error for %s: %+v", name, checks)
		}
	}
}

func TestDoctorJSONAndExitStatus(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(map[bool]string{false: "healthy", true: "broken"}[broken], func(t *testing.T) {
			db := t.TempDir()
			t.Setenv("ADPM_PREFIX", t.TempDir())
			if broken {
				if err := os.WriteFile(filepath.Join(db, "owners.json"), []byte("invalid"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := newDoctorCommand()
			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetErr(&bytes.Buffer{})
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			cmd.SetArgs([]string{"--db", db, "--json"})
			err := cmd.Execute()
			if (err != nil) != broken {
				t.Fatalf("unexpected error: %v", err)
			}
			var report struct {
				Checks []doctorCheck
				Errors int
			}
			if err := json.Unmarshal(output.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Checks) == 0 || (report.Errors > 0) != broken {
				t.Fatalf("unexpected report: %+v", report)
			}
		})
	}
}
