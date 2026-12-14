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

	"github.com/afterdarksys/adpm/internal/pacmansync"
	"github.com/afterdarksys/adpm/internal/state"
	"github.com/spf13/cobra"
)

func pacmanDB(cmd *cobra.Command) (string, error) {
	value, _ := cmd.Flags().GetString("db")
	return state.DatabasePath(value)
}

func printPacman(cmd *cobra.Command, s *pacmansync.Snapshot) error {
	jsonOutput, _ := cmd.Flags().GetBool("json")
	if jsonOutput {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(s)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Pacman observation %s: %d packages, %d configuration files\n", s.ObservedAt.Format(time.RFC3339), len(s.Packages), len(s.Configs))
	for _, c := range s.Changes {
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s: %v -> %v\n", c.Kind, c.Package, c.Before, c.After)
	}
	for _, c := range s.Configs {
		if c.Status != "unchanged" || c.PacNew != "" || c.PacSave != "" || c.Error != "" {
			fmt.Fprintf(cmd.OutOrStdout(), "config %s: %s (orphaned=%t, pacnew=%t, pacsave=%t) %s\n", c.Path, c.Status, c.Orphaned, c.PacNew != "", c.PacSave != "", c.Error)
		}
	}
	if !s.UpdatesChecked {
		fmt.Fprintln(cmd.OutOrStdout(), "Pacman updates: not checked successfully (use sync --updates)")
	}
	for _, u := range s.Updates {
		fmt.Fprintf(cmd.OutOrStdout(), "update available: %s %s (%s)\n", u.Package, u.Available, u.Repository)
	}
	if s.UpdatesChecked && len(s.Updates) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "Pacman updates: none available")
	}
	if s.UpdateError != "" {
		fmt.Fprintln(cmd.OutOrStdout(), s.UpdateError)
	}
	return nil
}

func newPacmanCommand() *cobra.Command {
	pacman := &cobra.Command{Use: "pacman", Aliases: []string{"arch"}, Short: "Track and manage native Pacman packages and configuration drift"}
	pacman.PersistentFlags().String("db", "", "ADPM database (native state is stored separately under pacman/)")
	pacman.PersistentFlags().Bool("json", false, "Print snapshots as JSON (one object per watch observation)")
	sync := &cobra.Command{Use: "sync", Short: "Observe Pacman packages, changes, and configuration files", Args: cobra.NoArgs}
	sync.Flags().Bool("updates", false, "Also check pacman repositories for available updates (may access network)")
	sync.Flags().Duration("watch", 0, "Repeat observations at this interval, e.g. 1m; zero runs once")
	sync.Flags().Duration("timeout", 2*time.Minute, "Timeout for each observation")
	sync.RunE = func(cmd *cobra.Command, args []string) error {
		db, err := pacmanDB(cmd)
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
			s, err := pacmansync.Sync(observation, db, updates, nil)
			cancel()
			if s != nil {
				if printErr := printPacman(cmd, s); printErr != nil {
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
	status := &cobra.Command{Use: "status", Short: "Read the last Pacman snapshot (does not query the host)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		db, err := pacmanDB(cmd)
		if err != nil {
			return err
		}
		s, err := pacmansync.Load(db)
		if err != nil {
			return err
		}
		return printPacman(cmd, s)
	}}
	accept := &cobra.Command{Use: "accept-config /absolute/path", Short: "Replace a reviewed config with its observed .pacnew, keeping a backup", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		db, err := pacmanDB(cmd)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
		defer cancel()
		backup, err := pacmansync.AcceptConfig(ctx, db, args[0], nil)
		if backup != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Configuration backup: %s\n", backup)
		}
		if err != nil {
			return err
		}
		s, err := pacmansync.Sync(ctx, db, false, nil)
		if s != nil {
			if printErr := printPacman(cmd, s); printErr != nil {
				return printErr
			}
		}
		if err != nil {
			return fmt.Errorf("configuration applied but snapshot refresh failed: %w", err)
		}
		return nil
	}}
	pacman.AddCommand(sync, status, accept)
	for _, operation := range []string{"install", "install-file", "remove", "upgrade"} {
		op := operation
		command := &cobra.Command{Use: op + " [package...]", Short: "Run native " + op + " and synchronize Pacman state", Args: cobra.MinimumNArgs(1)}
		if op == "upgrade" {
			command.Args = cobra.NoArgs
			command.Use = "upgrade"
			command.Short = "Upgrade the complete Arch system and synchronize state"
		}
		command.Flags().Bool("yes", false, "Pass --noconfirm to pacman")
		command.RunE = func(cmd *cobra.Command, args []string) error {
			for _, arg := range args {
				if strings.HasPrefix(arg, "-") {
					return fmt.Errorf("package names cannot start with '-'")
				}
			}
			db, err := pacmanDB(cmd)
			if err != nil {
				return err
			}
			if _, err := exec.LookPath("pacman"); err != nil {
				return fmt.Errorf("pacman is required: %w", err)
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 2*time.Minute)
			_, err = pacmansync.Sync(ctx, db, false, nil)
			cancel()
			if err != nil {
				return err
			}
			nativeArgs := []string{"-Syu"}
			if op == "remove" {
				nativeArgs = []string{"-R"}
			}
			if op == "install-file" {
				nativeArgs = []string{"-U"}
			}
			yes, _ := cmd.Flags().GetBool("yes")
			if yes {
				nativeArgs = append(nativeArgs, "--noconfirm")
			}
			nativeArgs = append(nativeArgs, "--")
			nativeArgs = append(nativeArgs, args...)
			native := exec.CommandContext(cmd.Context(), "pacman", nativeArgs...)
			native.Stdin, native.Stdout, native.Stderr = cmd.InOrStdin(), cmd.ErrOrStderr(), cmd.ErrOrStderr()
			operationErr := native.Run()
			ctx, cancel = context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			s, syncErr := pacmansync.Sync(ctx, db, false, nil)
			if s != nil {
				syncErr = errors.Join(syncErr, printPacman(cmd, s))
			}
			return errors.Join(operationErr, syncErr)
		}
		pacman.AddCommand(command)
	}
	return pacman
}

func init() { rootCmd.AddCommand(newPacmanCommand()) }
