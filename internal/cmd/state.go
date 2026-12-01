package cmd

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/afterdarksys/adpm/internal/state"
	"github.com/spf13/cobra"
)

func printStateJSON(value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(encoded))
	return nil
}

var historyCmd = &cobra.Command{
	Use:   "history [package]",
	Short: "Show the durable package and build event history",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dbFlag, _ := cmd.Flags().GetString("db")
		db, err := state.DatabasePath(dbFlag)
		if err != nil {
			return err
		}
		pkg := ""
		if len(args) == 1 {
			pkg = args[0]
		}
		events, err := state.ReadHistory(db, pkg)
		if err != nil {
			return err
		}
		return printStateJSON(events)
	},
}

var statusCmd = &cobra.Command{
	Use:   "status [package]",
	Short: "Show current ADPM-installed package state",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dbFlag, _ := cmd.Flags().GetString("db")
		db, err := state.DatabasePath(dbFlag)
		if err != nil {
			return err
		}
		if len(args) == 1 {
			record, err := state.ReadInstalled(db, args[0])
			if err != nil {
				return err
			}
			return printStateJSON(record)
		}
		records, err := state.ListInstalled(db)
		if err != nil {
			return err
		}
		return printStateJSON(records)
	},
}

var ownsCmd = &cobra.Command{
	Use:   "owns [path...]",
	Short: "Show which installed package owns a file",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dbFlag, _ := cmd.Flags().GetString("db")
		db, err := state.DatabasePath(dbFlag)
		if err != nil {
			return err
		}
		var failed []error
		for _, path := range args {
			owner, err := state.OwnerOf(db, path)
			if err != nil {
				failed = append(failed, err)
				continue
			}
			fmt.Printf("%s-%s\n", owner.Package, owner.Version)
		}
		return errors.Join(failed...)
	},
}

func init() {
	historyCmd.Flags().String("db", "", "Package database (default: ADPM_DB or ~/.local/share/adpm)")
	statusCmd.Flags().String("db", "", "Package database (default: ADPM_DB or ~/.local/share/adpm)")
	ownsCmd.Flags().String("db", "", "Package database (default: ADPM_DB or ~/.local/share/adpm)")
	rootCmd.AddCommand(historyCmd, statusCmd, ownsCmd)
}
