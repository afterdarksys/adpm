package cmd

import (
	"fmt"

	"github.com/afterdarksys/adpm/internal/install"
	"github.com/spf13/cobra"
)

var installCmd = &cobra.Command{
	Use:   "install [archive]",
	Short: "Install, uninstall, upgrade, or roll back an ADPM package",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		list, _ := cmd.Flags().GetBool("list")
		uninstall, _ := cmd.Flags().GetString("uninstall")
		upgrade, _ := cmd.Flags().GetString("upgrade")
		rollback, _ := cmd.Flags().GetString("rollback")
		system, _ := cmd.Flags().GetBool("system")
		verify, _ := cmd.Flags().GetBool("verify")
		verifyReq, _ := cmd.Flags().GetBool("verify-required")
		opts := install.Options{System: system, Verify: verify || verifyReq, VerifyRequired: verifyReq}
		switch {
		case list:
			return opts.List()
		case uninstall != "":
			return opts.Uninstall(uninstall)
		case upgrade != "":
			return opts.Upgrade(upgrade)
		case rollback != "":
			return opts.Rollback(rollback)
		case len(args) == 0:
			return fmt.Errorf("must specify a package archive or an action flag")
		default:
			return opts.Install(args[0])
		}
	},
}

func init() {
	rootCmd.AddCommand(installCmd)
	installCmd.Flags().Bool("list", false, "List installed packages")
	installCmd.Flags().String("uninstall", "", "Uninstall package by name")
	installCmd.Flags().String("upgrade", "", "Upgrade package from archive")
	installCmd.Flags().String("rollback", "", "Restore the package snapshot saved by its last upgrade")
	installCmd.Flags().Bool("system", false, "Install system-wide (requires root)")
	installCmd.Flags().Bool("verify", false, "Verify package checksum and GPG signature before install")
	installCmd.Flags().Bool("verify-required", false, "Require a detached signature and checksum (fails if missing)")
}
