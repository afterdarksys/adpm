package cmd

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/scan"
	"github.com/spf13/cobra"
)

var scanCmd = &cobra.Command{
	Use: "scan [archive.adpm]", Short: "Scan a package; unavailable scans and unknown coverage fail", Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, err := os.MkdirTemp("", "adpm-scan-tree-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(root)
		if err := pkgarchive.ExtractAuto(args[0], root); err != nil {
			return err
		}
		offline, _ := cmd.Flags().GetBool("offline")
		report, scanErr := scan.Tree(cmd.Context(), root, "", offline, cmd.ErrOrStderr())
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(report); err != nil {
			return err
		}
		if scanErr != nil {
			return scanErr
		}
		fail, _ := cmd.Flags().GetBool("fail-on-violation")
		if fail && report.Status == "findings" {
			return fmt.Errorf("scan found %d vulnerabilities", report.Vulnerabilities)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(scanCmd)
	scanCmd.Flags().Bool("fail-on-violation", false, "Fail if any vulnerability is found")
	scanCmd.Flags().Bool("offline", false, "Use cached scanner databases without network updates")
}
