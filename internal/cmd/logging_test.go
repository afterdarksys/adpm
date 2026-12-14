package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterdarksys/adpm/internal/logging"
	"github.com/spf13/cobra"
)

func TestLoggingCLIHelper(t *testing.T) {
	if os.Getenv("ADPM_LOG_TEST_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			rootCmd.SetArgs(os.Args[i+1:])
			break
		}
	}
	Execute()
	os.Exit(0)
}

func TestLoggingCLIOutcomes(t *testing.T) {
	for _, scenario := range []struct {
		name string
		args []string
		fail bool
	}{
		{"success", []string{"config"}, false},
		{"returned-error", []string{"list", "--repo", "missing"}, true},
		{"legacy-exit", []string{"repo", "search", "/nonexistent/adpm-test/index.json"}, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "logs", "actions.jsonl")
			cfg := filepath.Join(dir, "adpm.cfg")
			if err := os.WriteFile(cfg, []byte("logging:\n  file: "+path+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			command := exec.Command(os.Args[0], append([]string{"-test.run=^TestLoggingCLIHelper$", "--", "--config", cfg}, scenario.args...)...)
			command.Env = append(os.Environ(), "ADPM_LOG_TEST_HELPER=1", "HOME="+dir, "ADPM_CONFIG=", "ADPM_AUTO_CONFIG=", "ADPM_LOG_FILE=")
			output, err := command.CombinedOutput()
			if (err != nil) != scenario.fail {
				t.Fatalf("%v: %s", err, output)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 2 {
				t.Fatalf("%s", data)
			}
			var start, end logging.Event
			if err := json.Unmarshal([]byte(lines[0]), &start); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(lines[1]), &end); err != nil {
				t.Fatal(err)
			}
			code := 0
			if scenario.fail {
				code = 1
			}
			if end.ExitCode == nil || *end.ExitCode != code || start.InvocationID != end.InvocationID {
				t.Fatalf("%s", data)
			}
		})
	}
}

func TestLoggingOverridesAndValidation(t *testing.T) {
	dir := t.TempDir()
	oldConfig, oldLog := effectiveConfig, commandLog
	t.Cleanup(func() { effectiveConfig, commandLog = oldConfig, oldLog })
	t.Setenv("ADPM_LOG_FILE", filepath.Join(dir, "env.jsonl"))
	effectiveConfig = map[string]interface{}{"logging": map[string]interface{}{"enabled": false, "file": filepath.Join(dir, "config.jsonl")}}
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().String("log-file", "", "")
	cmd.Flags().String("log-level", "info", "")
	path := filepath.Join(dir, "flag.jsonl")
	if err := cmd.Flags().Set("log-file", path); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Flags().Set("log-level", "error"); err != nil {
		t.Fatal(err)
	}
	if err := startCommandLogging(cmd, dir); err != nil {
		t.Fatal(err)
	}
	if err := finishCommandLogging(1); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "\n") != 1 {
		t.Fatalf("%s", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "env.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("environment path used: %v", err)
	}
	effectiveConfig = map[string]interface{}{"logging": map[string]interface{}{"filee": path}}
	if err := startCommandLogging(cmd, dir); err == nil {
		t.Fatal("unknown logging setting accepted")
	}
}
