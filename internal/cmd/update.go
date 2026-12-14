package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/afterdarksys/adpm/internal/config"
	"github.com/afterdarksys/adpm/internal/repository"
	"github.com/afterdarksys/adpm/internal/security"
	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/afterdarksys/adpm/internal/state"
	"github.com/afterdarksys/adpm/internal/update"
	"github.com/spf13/cobra"
)

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Check configured repositories for package versions",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		repos, err := config.Repositories(effectiveConfig)
		if err != nil {
			return err
		}
		if len(repos) == 0 {
			return fmt.Errorf("no repositories configured; add repositories to /etc/adpm/adpm.cfg")
		}
		installed, err := installedVersions()
		if err != nil {
			return err
		}
		policy, err := security.LoadSystem()
		if err != nil {
			return err
		}
		db, err := state.DatabasePath("")
		if err != nil {
			return err
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		trust := sign.DefaultTrustDirs(home, os.Getenv("ADPM_TRUSTED_KEY_DIR"))
		if policy.Version != 0 || os.Geteuid() == 0 {
			trust = sign.SystemTrustDirs("")
		}
		client := repository.Client{CacheDir: filepath.Join(db, "repository-cache"), TrustDirs: trust, KeyScopes: policy.Repositories, RequireVersion: policy.RequireCatalogVersion}
		reports, err := update.CheckAuthenticated(cmd.Context(), repos, installed, client, policy.DenyLocal)
		writer := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(writer, "REPOSITORY\tPACKAGE\tAVAILABLE\tINSTALLED\tSTATUS")
		for _, report := range reports {
			current := report.Installed
			if current == "" {
				current = "-"
			}
			fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n", report.Repository, report.Name, report.Version, current, report.Status)
		}
		if flushErr := writer.Flush(); flushErr != nil {
			return flushErr
		}
		return err
	},
}

func init() {
	rootCmd.AddCommand(updateCmd)
}

func installedVersions() (map[string]string, error) {
	db, err := state.DatabasePath("")
	if err != nil {
		return nil, err
	}
	records, err := state.ListInstalled(db)
	if err != nil {
		return nil, err
	}
	installed := make(map[string]string, len(records))
	for _, record := range records {
		name, _ := record["name"].(string)
		version, _ := record["version"].(string)
		if name != "" {
			installed[name] = version
		}
	}
	return installed, nil
}
