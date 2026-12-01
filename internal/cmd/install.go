package cmd

import (
	"fmt"

	"github.com/afterdarksys/adpm/internal/install"
	"github.com/spf13/cobra"
)

var installCmd = &cobra.Command{
	Use:   "install [archive | package[@constraint] ...]",
	Short: "Install, uninstall, upgrade, or roll back an ADPM package",
	Args:  cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		list, _ := cmd.Flags().GetBool("list")
		uninstall, _ := cmd.Flags().GetString("uninstall")
		upgrade, _ := cmd.Flags().GetString("upgrade")
		rollback, _ := cmd.Flags().GetString("rollback")
		system, _ := cmd.Flags().GetBool("system")
		verify, _ := cmd.Flags().GetBool("verify")
		verifyReq, _ := cmd.Flags().GetBool("verify-required")
		root, _ := cmd.Flags().GetString("root")
		platform, _ := cmd.Flags().GetString("platform")
		chroot, _ := cmd.Flags().GetBool("chroot")
		recover, _ := cmd.Flags().GetBool("recover")
		opts := install.Options{Root: root, TargetPlatform: platform, Chroot: chroot, System: system, Verify: verify || verifyReq, VerifyRequired: verifyReq}
		catalogs, _ := cmd.Flags().GetStringArray("repo")
		plan, _ := cmd.Flags().GetBool("plan")
		if len(catalogs) > 0 || plan {
			if len(args) == 0 || list || uninstall != "" || upgrade != "" || rollback != "" || recover {
				return fmt.Errorf("--repo/--plan require package requests and cannot be combined with lifecycle actions")
			}
			return opts.ResolveInstall(args, catalogs, plan)
		}
		if len(args) > 1 {
			return fmt.Errorf("multiple package requests require --repo")
		}
		switch {
		case recover:
			return opts.Recover()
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
	installCmd.Flags().StringArray("repo", nil, "Local repository directory or catalog to resolve packages from (repeatable)")
	installCmd.Flags().Bool("plan", false, "Print the resolved package set as JSON without installing")
	installCmd.Flags().String("root", "", "Install into an existing OS root with a separate ledger")
	installCmd.Flags().String("platform", "", "Target platform for --root (default host)")
	installCmd.Flags().Bool("chroot", false, "Run hooks inside the target root (Linux, requires root and target runtimes)")
	installCmd.Flags().Bool("recover", false, "Restore an interrupted installation from its journal")
	installCmd.Flags().Bool("list", false, "List installed packages")
	installCmd.Flags().String("uninstall", "", "Uninstall package by name")
	installCmd.Flags().String("upgrade", "", "Upgrade package from archive")
	installCmd.Flags().String("rollback", "", "Restore the package snapshot saved by its last upgrade")
	installCmd.Flags().Bool("system", false, "Install system-wide (requires root)")
	installCmd.Flags().Bool("verify", false, "Verify package checksum and signature before install")
	installCmd.Flags().Bool("verify-required", false, "Require an Ed25519 or GPG signature and a checksum")
}
