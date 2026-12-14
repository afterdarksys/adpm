package cmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/afterdarksys/adpm/internal/config"
	"github.com/afterdarksys/adpm/internal/update"
	"github.com/spf13/cobra"
)

func newCatalogCommand(use, short string, search, refresh bool) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs}
	if search {
		cmd.Args = cobra.ExactArgs(1)
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		repos, err := config.Repositories(effectiveConfig)
		if err != nil {
			return err
		}
		selected, _ := cmd.Flags().GetString("repo")
		if selected != "" {
			filtered := []config.Repository{}
			for _, repo := range repos {
				if repo.Name == strings.TrimPrefix(selected, "@") {
					filtered = append(filtered, repo)
				}
			}
			if len(filtered) == 0 {
				return fmt.Errorf("unknown configured repository %q", selected)
			}
			repos = filtered
		}
		if len(repos) == 0 {
			return fmt.Errorf("no repositories configured; add repositories with url or path to adpm.cfg")
		}
		client, denyLocal, err := catalogClient(cmd)
		if err != nil {
			return err
		}
		reports, readErr := update.CheckAuthenticated(cmd.Context(), repos, nil, client, denyLocal)
		if refresh {
			if readErr != nil {
				return readErr
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Refreshed %d repositories (%d package entries).\n", len(repos), len(reports))
			return nil
		}
		matches := make([]update.Report, 0)
		for _, report := range reports {
			if !search || strings.Contains(strings.ToLower(report.Name), strings.ToLower(args[0])) {
				matches = append(matches, report)
			}
		}
		asJSON, _ := cmd.Flags().GetBool("json")
		if asJSON {
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(matches); err != nil {
				return err
			}
		} else {
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "REPOSITORY\tPACKAGE\tVERSION")
			for _, entry := range matches {
				fmt.Fprintf(w, "%s\t%s\t%s\n", entry.Repository, entry.Name, entry.Version)
			}
			if err := w.Flush(); err != nil {
				return err
			}
		}
		return readErr
	}
	cmd.Flags().String("repo", "", "Limit to a configured repository name")
	if !refresh {
		cmd.Flags().Bool("offline", false, "Read cached catalogs without contacting repositories")
		cmd.Flags().Bool("json", false, "Output package entries as JSON")
	}
	return cmd
}

func init() {
	rootCmd.AddCommand(newCatalogCommand("list", "List packages in configured repositories", false, false))
	rootCmd.AddCommand(newCatalogCommand("search QUERY", "Search configured repositories by package name", true, false))
	repoCmd.AddCommand(newCatalogCommand("refresh", "Fetch and cache configured package catalogs without installing packages", false, true))
}
