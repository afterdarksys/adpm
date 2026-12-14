// Package scan distinguishes findings from scanner failures and unknown coverage.
package scan

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Report struct {
	Status          string          `json:"status"`
	Packages        int             `json:"packages"`
	Vulnerabilities int             `json:"vulnerabilities"`
	Results         json.RawMessage `json:"results,omitempty"`
}

func Tree(ctx context.Context, root, scanner string, offline bool, stderr io.Writer) (Report, error) {
	result := Report{Status: "error"}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if scanner == "" {
		scanner = "trivy"
	}
	dir, err := os.MkdirTemp("", "adpm-scan-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte("{}"), 0600); err != nil {
		return result, err
	}
	output := filepath.Join(dir, "report.json")
	args := []string{"fs", "--config", config, "--scanners", "vuln", "--format", "json", "--output", output, "--list-all-pkgs", "--exit-code", "0", "--ignorefile", os.DevNull, "--ignore-unfixed=false", "--severity", "UNKNOWN,LOW,MEDIUM,HIGH,CRITICAL"}
	if offline {
		args = append(args, "--offline-scan", "--skip-db-update", "--skip-java-db-update")
	}
	args = append(args, root)
	command := exec.CommandContext(ctx, scanner, args...)
	command.Dir = dir
	command.Stderr = stderr
	for _, env := range os.Environ() {
		if !strings.HasPrefix(env, "TRIVY_") {
			command.Env = append(command.Env, env)
		}
	}
	if err := command.Run(); err != nil {
		return result, fmt.Errorf("scan unavailable or failed: %w", err)
	}
	f, err := os.Open(output)
	if err != nil {
		return result, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (32<<20)+1))
	if err != nil {
		return result, err
	}
	if len(data) > 32<<20 {
		return result, fmt.Errorf("scan report exceeds 32 MiB")
	}
	var report struct {
		SchemaVersion int
		Results       []struct {
			Packages        []json.RawMessage
			Vulnerabilities []json.RawMessage
		}
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return result, fmt.Errorf("invalid scanner report: %w", err)
	}
	if report.SchemaVersion != 2 {
		return result, fmt.Errorf("unsupported scanner report schema")
	}
	for _, r := range report.Results {
		result.Packages += len(r.Packages)
		result.Vulnerabilities += len(r.Vulnerabilities)
	}
	result.Results = data
	if result.Vulnerabilities > 0 {
		result.Status = "findings"
		return result, nil
	}
	if result.Packages == 0 {
		result.Status = "unknown"
		return result, fmt.Errorf("scanner identified no packages; coverage unknown")
	}
	result.Status = "passed"
	return result, nil
}
