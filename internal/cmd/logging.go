package cmd

import (
	"fmt"
	"os"

	adpmconfig "github.com/afterdarksys/adpm/internal/config"
	"github.com/afterdarksys/adpm/internal/logging"
	"github.com/spf13/cobra"
)

var commandLog *logging.Logger

func startCommandLogging(cmd *cobra.Command, home string) error {
	settings, err := adpmconfig.LoggingSettings(effectiveConfig)
	if err != nil {
		return err
	}
	if value := os.Getenv("ADPM_LOG_FILE"); value != "" {
		settings.File = value
		enabled := true
		settings.Enabled = &enabled
	}
	if cmd.Flags().Changed("log-file") {
		settings.File, _ = cmd.Flags().GetString("log-file")
		enabled := true
		settings.Enabled = &enabled
	}
	if cmd.Flags().Changed("log-level") {
		settings.Level, _ = cmd.Flags().GetString("log-level")
	}
	if settings.Enabled != nil && !*settings.Enabled {
		return nil
	}
	if settings.File == "" {
		if settings.Enabled != nil && *settings.Enabled {
			return fmt.Errorf("logging.file is required when logging is enabled")
		}
		return nil
	}
	logger, err := logging.New(expandConfiguredPath(settings.File, home), settings.Level, cmd.CommandPath())
	if err != nil {
		return fmt.Errorf("initialize file logging: %w", err)
	}
	if err := logger.Start(); err != nil {
		return fmt.Errorf("write command start log: %w", err)
	}
	commandLog = logger
	return nil
}

func finishCommandLogging(code int) error {
	if commandLog == nil {
		return nil
	}
	logger := commandLog
	commandLog = nil
	if err := logger.Finish(code); err != nil {
		return fmt.Errorf("write command completion log (operation may already have completed): %w", err)
	}
	return nil
}

// Legacy Run handlers exit directly; preserve their failure status and flush logs.
func exitCommand(code int) {
	if err := finishCommandLogging(code); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func init() {
	rootCmd.PersistentFlags().String("log-file", "", "Append command events to a JSON Lines file (also ADPM_LOG_FILE)")
	rootCmd.PersistentFlags().String("log-level", "info", "File logging threshold: info or error")
}
