package cmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
)

func TestConfigWriteNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "adpm.cfg")
	if err := writeNewConfig(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := writeNewConfig(path, []byte("second")); err == nil {
		t.Fatal("overwrote existing file")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "first" {
		t.Fatalf("%s %v", data, err)
	}
}

func TestVerifyDefaults(t *testing.T) {
	if err := verifyDefaults(map[string]interface{}{"defaults": map[string]interface{}{"sync": map[string]interface{}{"watch": "5m"}}}); err != nil {
		t.Fatal(err)
	}
	for _, defaults := range []map[string]interface{}{
		{"nonexistent": map[string]interface{}{}},
		{"install": map[string]interface{}{"nonexistent": true}},
		{"install": map[string]interface{}{"verify": "invalid"}},
	} {
		if err := verifyDefaults(map[string]interface{}{"defaults": defaults}); err == nil {
			t.Fatalf("accepted %+v", defaults)
		}
	}
}

func TestDistShowUsesImportedMetadata(t *testing.T) {
	old := effectiveConfig
	t.Cleanup(func() { effectiveConfig = old })
	effectiveConfig = map[string]interface{}{"distribution": map[string]interface{}{"id": "saved-host"}}
	command := &cobra.Command{Use: "config"}
	command.Flags().Bool("dist-show", true, "")
	var out bytes.Buffer
	command.SetOut(&out)
	if err := runConfig(command, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte("saved-host")) {
		t.Fatal(out.String())
	}
}

func TestConfigDetectVerifyCLI(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.cfg")
	output := filepath.Join(dir, "detected.cfg")
	missingLog := filepath.Join(dir, "must-not-exist", "actions.jsonl")
	if err := os.WriteFile(input, []byte("database: /custom/adpm\nlogging:\n  enabled: false\n  file: "+missingLog+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) []byte {
		t.Helper()
		command := exec.Command(os.Args[0], append([]string{"-test.run=^TestLoggingCLIHelper$", "--"}, args...)...)
		command.Env = append(os.Environ(), "ADPM_LOG_TEST_HELPER=1", "HOME="+dir, "ADPM_CONFIG=", "ADPM_AUTO_CONFIG=", "ADPM_LOG_FILE=")
		data, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		return data
	}
	run("config", "--config", input, "--auto-detect", "--output", output)
	data, err := os.ReadFile(output)
	if err != nil || !bytes.Contains(data, []byte("/custom/adpm")) || !bytes.Contains(data, []byte("distribution:")) {
		t.Fatalf("%s %v", data, err)
	}
	run("config", "--config", output, "--verify")
	if data := run("config", "--config", output, "--dist-show"); !bytes.Contains(data, []byte("detected_at:")) {
		t.Fatal(string(data))
	}
	// Even enabled logging must not create files during a verification-only run.
	if err := os.WriteFile(input, []byte("logging:\n  file: "+missingLog+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("config", "--config", input, "--verify")
	if _, err := os.Stat(missingLog); !os.IsNotExist(err) {
		t.Fatalf("verification created log: %v", err)
	}
}
