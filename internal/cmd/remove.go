package cmd

import (
	"github.com/afterdarksys/adpm/internal/install"
	"github.com/spf13/cobra"
)

var removeCmd = &cobra.Command{
	Use: "remove PACKAGE...", Short: "Remove a package set in one recoverable transaction", Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		root, _ := cmd.Flags().GetString("root")
		system, _ := cmd.Flags().GetBool("system")
		return (install.Options{Root: root, System: system, Context: cmd.Context()}).Remove(args)
	},
}

func init() {
	rootCmd.AddCommand(removeCmd)
	removeCmd.Flags().String("root", "", "Prepared target root")
	removeCmd.Flags().Bool("system", false, "Remove system-wide packages")
}
