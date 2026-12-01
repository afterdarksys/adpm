package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/afterdarksys/adpm/internal/install"
	"github.com/afterdarksys/adpm/internal/state"
	"github.com/spf13/cobra"
)

type doctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// collectDoctorChecks only reads local state; it neither runs tools nor repairs files.
func collectDoctorChecks(db, prefix, hostOS string, lookPath func(string) (string, error)) []doctorCheck {
	checks := []doctorCheck{}
	add := func(name, status, message, hint string) {
		checks = append(checks, doctorCheck{name, status, message, hint})
	}
	platform, err := install.Platform()
	if err != nil {
		add("platform", "error", err.Error(), "Use a supported macOS or Linux host architecture.")
	} else {
		add("platform", "ok", platform, "")
	}
	for _, item := range []struct{ name, path string }{{"database", db}, {"prefix", prefix}} {
		info, err := os.Stat(item.path)
		switch {
		case os.IsNotExist(err):
			add(item.name, "warn", item.path+" does not exist yet", "A first installation normally creates this directory.")
		case err != nil:
			add(item.name, "error", err.Error(), "Check the configured path and directory access.")
		case !info.IsDir():
			add(item.name, "error", item.path+" is not a directory", "Configure a directory for this path.")
		default:
			add(item.name, "ok", item.path, "")
		}
	}
	bin := filepath.Join(prefix, "bin")
	onPath := false
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		abs, err := filepath.Abs(entry)
		if err == nil && abs == bin {
			onPath = true
		}
	}
	if onPath {
		add("path", "ok", bin+" is on PATH", "")
	} else {
		add("path", "warn", bin+" is not on PATH", "Add the install prefix's bin directory to your shell PATH.")
	}
	records, err := state.ListInstalled(db)
	if err != nil {
		add("installed", "error", err.Error(), "Inspect the installed records; restore damaged state from a trusted backup.")
	} else {
		add("installed", "ok", fmt.Sprintf("%d installed records readable", len(records)), "")
	}
	if _, err := state.ReadOwners(db); err != nil {
		add("ownership", "error", err.Error(), "Inspect owners.json; restore damaged state from a trusted backup.")
	} else {
		add("ownership", "ok", "Ownership ledger readable (or not yet created)", "")
	}
	_, err = os.Lstat(filepath.Join(db, "transaction", "journal.json"))
	switch {
	case err == nil:
		add("transaction", "error", "Installation journal is present", "If no installation is running, run adpm install --recover with the original database and prefix settings.")
	case os.IsNotExist(err):
		add("transaction", "ok", "No pending installation journal", "")
	default:
		add("transaction", "error", err.Error(), "Check access to the transaction directory.")
	}
	tools := []struct{ name, purpose string }{
		{"zstd", "Default archive compression; use --compress gzip when building without it."},
		{"xz", "XZ archive compression and extraction."},
		{"bzip2", "Legacy bzip2 archive creation."},
		{"bash", "Shell installation hooks."},
		{"python3", "Python installation hooks and wheel installation."},
	}
	if hostOS == "darwin" {
		tools = append(tools, struct{ name, purpose string }{"otool", "macOS native dependency discovery."}, struct{ name, purpose string }{"install_name_tool", "macOS native library relocation."})
	} else if hostOS == "linux" {
		tools = append(tools, struct{ name, purpose string }{"ldd", "Linux native dependency discovery."}, struct{ name, purpose string }{"patchelf", "Linux native library relocation."})
	}
	for _, tool := range tools {
		path, err := lookPath(tool.name)
		if err != nil {
			add("tool:"+tool.name, "warn", "Optional tool not available on PATH", tool.purpose+" Install this tool if you need that feature.")
		} else {
			add("tool:"+tool.name, "ok", path, "")
		}
	}
	return checks
}

func newDoctorCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use: "doctor", Short: "Diagnose local ADPM setup without changing files", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dbFlag, _ := cmd.Flags().GetString("db")
			db, err := state.DatabasePath(dbFlag)
			if err != nil {
				return err
			}
			prefix, err := state.PrefixPath()
			if err != nil {
				return err
			}
			db, err = filepath.Abs(db)
			if err != nil {
				return err
			}
			prefix, err = filepath.Abs(prefix)
			if err != nil {
				return err
			}
			checks := collectDoctorChecks(db, prefix, runtime.GOOS, exec.LookPath)
			failures, warnings := 0, 0
			for _, check := range checks {
				if check.Status == "error" {
					failures++
				}
				if check.Status == "warn" {
					warnings++
				}
			}
			asJSON, _ := cmd.Flags().GetBool("json")
			if asJSON {
				encoder := json.NewEncoder(cmd.OutOrStdout())
				encoder.SetIndent("", "  ")
				if err := encoder.Encode(struct {
					Checks   []doctorCheck `json:"checks"`
					Errors   int           `json:"errors"`
					Warnings int           `json:"warnings"`
				}{checks, failures, warnings}); err != nil {
					return err
				}
			} else {
				for _, check := range checks {
					fmt.Fprintf(cmd.OutOrStdout(), "[%s] %s: %s\n", strings.ToUpper(check.Status), check.Name, check.Message)
					if check.Hint != "" {
						fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", check.Hint)
					}
				}
				fmt.Fprintf(cmd.OutOrStdout(), "\n%d error(s), %d warning(s)\n", failures, warnings)
			}
			if failures > 0 {
				return fmt.Errorf("doctor found %d error(s)", failures)
			}
			return nil
		},
	}
	cmd.Flags().String("db", "", "Package database (default: ADPM_DB or ~/.local/share/adpm)")
	cmd.Flags().Bool("json", false, "Print machine-readable diagnostic results")
	return cmd
}

func init() { rootCmd.AddCommand(newDoctorCommand()) }
