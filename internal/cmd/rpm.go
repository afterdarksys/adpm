package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/afterdarksys/adpm/internal/rpmsync"
	"github.com/afterdarksys/adpm/internal/state"
	"github.com/spf13/cobra"
)

func rpmDB(cmd *cobra.Command) (string, error) {
	value, _ := cmd.Flags().GetString("db")
	return state.DatabasePath(value)
}

func printRPM(cmd *cobra.Command, s *rpmsync.Snapshot) error {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(s)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "RPM observation %s: %d packages, %d configuration files\n", s.ObservedAt.Format(time.RFC3339), len(s.Packages), len(s.Configs))
	for _, c := range s.Changes {
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s: %v -> %v\n", c.Kind, c.Package, c.Before, c.After)
	}
	for _, c := range s.Configs {
		if c.Status != "unchanged" || c.RPMNew != "" || c.RPMSave != "" || c.Error != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "config %s: %s (orphaned=%t, rpmnew=%t, rpmsave=%t) %s\n", c.Path, c.Status, c.Orphaned, c.RPMNew != "", c.RPMSave != "", c.Error)
		}
	}
	if !s.UpdatesChecked {
		fmt.Fprintln(cmd.OutOrStdout(), "RPM updates: not checked successfully (use sync --updates)")
	}
	for _, u := range s.Updates {
		fmt.Fprintf(cmd.OutOrStdout(), "update available: %s %s (%s)\n", u.Package, u.Available, u.Repository)
	}
	if s.UpdatesChecked && len(s.Updates) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "RPM updates: none available")
	}
	if s.UpdateError != "" {
		fmt.Fprintln(cmd.OutOrStdout(), s.UpdateError)
	}
	return nil
}

func newRPMCommand() *cobra.Command {
	rpm := &cobra.Command{Use: "rpm", Short: "Track and manage native RPM packages and configuration drift"}
	rpm.PersistentFlags().String("db", "", "ADPM database (native state is stored separately under rpm/)")
	rpm.PersistentFlags().Bool("json", false, "Print snapshots as JSON (one object per watch observation)")
	sync := &cobra.Command{Use: "sync", Short: "Observe RPM packages, changes, and configuration files", Args: cobra.NoArgs}
	sync.Flags().Bool("updates", false, "Also check DNF/YUM repositories for available updates (may access network)")
	sync.Flags().Duration("watch", 0, "Repeat observations at this interval, e.g. 1m; zero runs once")
	sync.Flags().Duration("timeout", 2*time.Minute, "Timeout for each observation")
	sync.RunE = func(cmd *cobra.Command, args []string) error {
		db, err := rpmDB(cmd)
		if err != nil {
			return err
		}
		updates, _ := cmd.Flags().GetBool("updates")
		interval, _ := cmd.Flags().GetDuration("watch")
		timeout, _ := cmd.Flags().GetDuration("timeout")
		if interval < 0 || (interval > 0 && interval < time.Second) || timeout <= 0 {
			return fmt.Errorf("watch must be zero or at least 1s; timeout must be positive")
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		for {
			observation, cancel := context.WithTimeout(ctx, timeout)
			s, err := rpmsync.Sync(observation, db, updates, nil)
			cancel()
			if s != nil {
				if printErr := printRPM(cmd, s); printErr != nil {
					return printErr
				}
			}
			if interval == 0 {
				return err
			}
			if err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), err)
			}
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
	}
	status := &cobra.Command{Use: "status", Short: "Read the last RPM snapshot (does not query the host)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		db, err := rpmDB(cmd)
		if err != nil {
			return err
		}
		s, err := rpmsync.Load(db)
		if err != nil {
			return err
		}
		return printRPM(cmd, s)
	}}
	accept := &cobra.Command{Use: "accept-config /absolute/path", Short: "Replace a reviewed config with its observed .rpmnew, keeping a backup", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		db, err := rpmDB(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
		defer cancel()
		backup, err := rpmsync.AcceptConfig(ctx, db, args[0], nil)
		if backup != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Configuration backup: %s\n", backup)
		}
		if err != nil {
			return err
		}
		s, err := rpmsync.Sync(ctx, db, false, nil)
		if s != nil {
			if printErr := printRPM(cmd, s); printErr != nil {
				return printErr
			}
		}
		if err != nil {
			return fmt.Errorf("configuration applied but snapshot refresh failed: %w", err)
		}
		return nil
	}}
	rpm.AddCommand(sync, status, accept)
	for _, operation := range []string{"install", "remove", "upgrade"} {
		op := operation
		command := &cobra.Command{Use: op + " [package...]", Short: "Run native " + op + " and synchronize RPM state", Args: cobra.MinimumNArgs(1)}
		command.Flags().Bool("yes", false, "Pass -y to DNF/YUM")
		command.RunE = func(cmd *cobra.Command, args []string) error {
			for _, arg := range args {
				if strings.HasPrefix(arg, "-") {
					return fmt.Errorf("package names cannot start with '-'")
				}
			}
			db, err := rpmDB(cmd)
			if err != nil {
				return err
			}
			backend := ""
			for _, name := range []string{"dnf", "yum"} {
				if _, err := exec.LookPath(name); err == nil {
					backend = name
					break
				}
			}
			if backend == "" {
				return fmt.Errorf("DNF or YUM is required")
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			_, err = rpmsync.Sync(ctx, db, false, nil)
			cancel()
			if err != nil {
				return err
			}
			nativeArgs := []string{op}
			yes, _ := cmd.Flags().GetBool("yes")
			if yes {
				nativeArgs = append(nativeArgs, "-y")
			}
			nativeArgs = append(nativeArgs, "--")
			nativeArgs = append(nativeArgs, args...)
			native := exec.CommandContext(cmd.Context(), backend, nativeArgs...)
			native.Stdin, native.Stdout, native.Stderr = cmd.InOrStdin(), cmd.ErrOrStderr(), cmd.ErrOrStderr()
			operationErr := native.Run()
			ctx, cancel = context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			s, syncErr := rpmsync.Sync(ctx, db, false, nil)
			if s != nil {
				syncErr = errors.Join(syncErr, printRPM(cmd, s))
			}
			return errors.Join(operationErr, syncErr)
		}
		rpm.AddCommand(command)
	}
	return rpm
}

func init() { rootCmd.AddCommand(newRPMCommand()) }
