package cmd

import (
	"fmt"

	"github.com/afterdarksys/adpm/internal/install"
	"github.com/spf13/cobra"
)

var permissionsCmd = &cobra.Command{
	Use:   "permissions [package]",
	Short: "Audit installed permissions and optionally repair unchanged files",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		db, _ := cmd.Flags().GetString("db")
		root, _ := cmd.Flags().GetString("root")
		system, _ := cmd.Flags().GetBool("system")
		repair, _ := cmd.Flags().GetBool("repair")
		asJSON, _ := cmd.Flags().GetBool("json")
		pkg := ""
		if len(args) == 1 {
			pkg = args[0]
		}
		findings, err := (install.Options{DB: db, Root: root, System: system}).AuditPermissions(pkg, repair)
		if err != nil {
			return err
		}
		if asJSON {
			if err := printStateJSON(findings); err != nil {
				return err
			}
		} else {
			for _, f := range findings {
				status := "FAIL"
				if f.Repaired {
					status = "REPAIRED"
				}
				fmt.Printf("%s %s %s: %s\n", status, f.Package, f.Path, f.Problem)
			}
			if len(findings) == 0 {
				fmt.Println("Permission audit passed.")
			}
		}
		for _, f := range findings {
			if !f.Repaired {
				return fmt.Errorf("permission audit found unresolved issues")
			}
		}
		return nil
	},
}

func init() {
	permissionsCmd.Flags().String("db", "", "Package database")
	permissionsCmd.Flags().String("root", "", "Installed target root")
	permissionsCmd.Flags().Bool("system", false, "Use system installation database")
	permissionsCmd.Flags().Bool("repair", false, "Restore recorded mode and owner on unchanged regular files")
	permissionsCmd.Flags().Bool("json", false, "Output structured findings")
	rootCmd.AddCommand(permissionsCmd)
}
