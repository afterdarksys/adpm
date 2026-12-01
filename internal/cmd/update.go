package cmd

import (
	"context"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/afterdarksys/adpm/internal/config"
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
		reports, err := update.Check(context.Background(), repos, installed, nil)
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
