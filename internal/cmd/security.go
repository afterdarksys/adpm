package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/afterdarksys/adpm/internal/advisory"
	"github.com/afterdarksys/adpm/internal/state"
	"github.com/spf13/cobra"
)

var securityCmd = &cobra.Command{
	Use: "security", Short: "Check installed package identities against security advisories", Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, _ := cmd.Flags().GetString("root")
		native, _ := cmd.Flags().GetBool("native")
		all, _ := cmd.Flags().GetBool("show-all")
		affected, _ := cmd.Flags().GetBool("show-affected")
		exploited, _ := cmd.Flags().GetBool("show-exploited")
		zero, _ := cmd.Flags().GetBool("show-0day")
		count := 0
		for _, v := range []bool{all, affected, exploited, zero} {
			if v {
				count++
			}
		}
		if count > 1 {
			return fmt.Errorf("choose one --show-* filter")
		}
		zeroURL, _ := cmd.Flags().GetString("zero-day-feed")
		if zero && zeroURL == "" {
			return fmt.Errorf("zero-day classification requires --zero-day-feed HTTPS_URL with source-confirmed CVEs; KEV alone does not establish zero-day status")
		}
		db, err := state.DatabasePath("")
		if err != nil {
			return err
		}
		if root != "" {
			root, err = filepath.Abs(root)
			if err != nil {
				return err
			}
			info, err := os.Stat(root)
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("target root is not a directory")
			}
			db = filepath.Join(root, "var/lib/adpm")
		}
		packages, err := advisory.Inventory(db)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
		defer cancel()
		if native {
			extra, err := advisory.Native(ctx, root, nil)
			if err != nil {
				return err
			}
			packages = append(packages, extra...)
		}
		offline, _ := cmd.Flags().GetBool("offline")
		refresh, _ := cmd.Flags().GetBool("refresh")
		if offline && refresh {
			return fmt.Errorf("--offline and --refresh cannot be combined")
		}
		age, _ := cmd.Flags().GetDuration("max-age")
		if age <= 0 {
			return fmt.Errorf("--max-age must be positive")
		}
		client := advisory.Client{CacheDir: filepath.Join(db, "security-cache"), Offline: offline, Refresh: refresh, MaxAge: age, ZeroDayURL: zeroURL}
		report, checkErr := client.Check(ctx, packages)
		// Totals and coverage describe the complete inventory regardless of display filtering.
		visible := []advisory.Row{}
		for _, row := range report.Packages {
			if all {
				visible = append(visible, row)
				continue
			}
			if row.Status != "affected" {
				continue
			}
			if exploited || zero {
				matched := []advisory.Finding{}
				for _, f := range row.Findings {
					if exploited && f.Exploited != nil && *f.Exploited || zero && f.ZeroDay != nil && *f.ZeroDay {
						matched = append(matched, f)
					}
				}
				if len(matched) == 0 {
					continue
				}
				row.Findings = matched
			}
			visible = append(visible, row)
		}
		report.Packages = visible
		asJSON, _ := cmd.Flags().GetBool("json")
		if asJSON {
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			if err := encoder.Encode(report); err != nil {
				return err
			}
		} else {
			writer := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(writer, "PACKAGE\tVERSION\tSOURCE\tSTATUS\tADVISORIES\tEXPLOITED\tZERO-DAY\tDETAIL")
			for _, row := range visible {
				ids := []string{}
				known, day := "unknown", "unknown"
				for _, f := range row.Findings {
					ids = append(ids, f.ID)
					if f.Exploited != nil {
						if *f.Exploited {
							known = "yes"
						} else if known != "yes" {
							known = "not-listed"
						}
					}
					if f.ZeroDay != nil && *f.ZeroDay {
						day = "confirmed"
					}
				}
				name := row.Name
				if row.Parent != "" {
					name += " (in " + row.Parent + ")"
				}
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", securityText(name), securityText(row.Version), securityText(row.Source), row.Status, securityText(strings.Join(ids, ",")), known, day, securityText(row.Error))
			}
			if err := writer.Flush(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%d inventory entries; %d affected; %d unknown coverage. No known advisories is not proof of safety.\n", len(packages), report.Affected, report.Unknown)
			sources := []string{}
			for source := range report.Sources {
				sources = append(sources, source)
			}
			sort.Strings(sources)
			for _, source := range sources {
				fmt.Fprintf(cmd.OutOrStdout(), "Source: %s (fetched %s)\n", securityText(source), report.Sources[source].Format(time.RFC3339))
			}
			for _, e := range report.Errors {
				fmt.Fprintln(cmd.ErrOrStderr(), securityText(e))
			}
		}
		if checkErr != nil {
			return checkErr
		}
		fail, _ := cmd.Flags().GetBool("fail-on-affected")
		if fail && report.Affected > 0 {
			return fmt.Errorf("installed inventory has known affected packages")
		}
		return nil
	},
}

func securityText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s)
}
func init() {
	rootCmd.AddCommand(securityCmd)
	securityCmd.Flags().String("root", "", "Prepared container or VM root (ADPM database under var/lib/adpm)")
	securityCmd.Flags().Bool("native", false, "Also inspect native Linux package inventory using host query tools")
	securityCmd.Flags().Bool("show-all", false, "Show every inventory entry, including unknown coverage")
	securityCmd.Flags().Bool("show-affected", false, "Show affected packages (default)")
	securityCmd.Flags().Bool("show-exploited", false, "Show affected CVEs present in CISA KEV")
	securityCmd.Flags().Bool("show-0day", false, "Show source-confirmed zero-days from --zero-day-feed")
	securityCmd.Flags().String("zero-day-feed", "", "HTTPS JSON feed of source-confirmed zero-days")
	securityCmd.Flags().Bool("offline", false, "Use fresh cached advisory data only")
	securityCmd.Flags().Bool("refresh", false, "Refresh advisory data regardless of cache age")
	securityCmd.Flags().Duration("max-age", 24*time.Hour, "Maximum accepted cache age")
	securityCmd.Flags().Bool("json", false, "Emit structured findings, source times, and coverage")
	securityCmd.Flags().Bool("fail-on-affected", false, "Exit unsuccessfully if any inventory entry is affected, regardless of display filter")
}
