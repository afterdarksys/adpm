package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	adpmconfig "github.com/afterdarksys/adpm/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"
)

func runConfig(cmd *cobra.Command, _ []string) error {
	detect, _ := cmd.Flags().GetBool("auto-detect")
	verify, _ := cmd.Flags().GetBool("verify")
	distShow, _ := cmd.Flags().GetBool("dist-show")
	output, _ := cmd.Flags().GetString("output")
	if output != "" && !detect {
		return fmt.Errorf("--output requires --auto-detect")
	}
	if verify {
		if err := adpmconfig.Verify(effectiveConfig); err != nil {
			return err
		}
		if err := verifyDefaults(effectiveConfig); err != nil {
			return err
		}
		if err := verifyDefaults(effectiveAuto); err != nil {
			return fmt.Errorf("automation: %w", err)
		}
		for _, key := range []string{"enabled", "non_interactive", "assume_yes"} {
			if v, ok := effectiveAuto[key]; ok {
				if _, ok := v.(bool); !ok {
					return fmt.Errorf("automation.%s must be a boolean", key)
				}
			}
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Configuration valid (syntax and supported settings; repository reachability, file permissions, and native source drift are not checked).")
		return nil
	}
	var value interface{}
	if detect {
		d, err := adpmconfig.DetectDistribution("/", runtime.GOOS)
		if err != nil {
			return err
		}
		// Round-trip to keep the live merged configuration untouched.
		data, err := yaml.Marshal(effectiveConfig)
		if err != nil {
			return err
		}
		generated := map[string]interface{}{}
		if err := yaml.Unmarshal(data, &generated); err != nil {
			return err
		}
		database, prefix, logFile := "~/.local/share/adpm", "~/.local", "~/.local/state/adpm/actions.jsonl"
		if os.Geteuid() == 0 {
			database, prefix, logFile = "/var/lib/adpm", "/usr/local", "/var/log/adpm/actions.jsonl"
		}
		for key, val := range map[string]interface{}{"database": database, "prefix": prefix, "logging": map[string]interface{}{"file": logFile, "level": "info"}} {
			if _, ok := generated[key]; !ok {
				generated[key] = val
				d.Notes = append(d.Notes, "Generated missing ADPM setting: "+key+" (execution identity default).")
			}
		}
		generated["distribution"] = d
		value = generated
	} else if distShow {
		stored, ok := effectiveConfig["distribution"]
		if !ok {
			return fmt.Errorf("no imported distribution metadata; use adpm config --auto-detect --output PATH, then load PATH with --config")
		}
		value = map[string]interface{}{"distribution": stored, "config_sources": configSources}
	} else {
		value = map[string]interface{}{"cli": effectiveConfig, "automation": effectiveAuto, "sources": map[string]interface{}{"cli": configSources, "automation": autoConfigSources}}
	}
	encoded, err := yaml.Marshal(value)
	if err != nil {
		return err
	}
	if output == "" {
		_, err = cmd.OutOrStdout().Write(encoded)
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	output = expandConfiguredPath(output, home)
	if err := writeNewConfig(output, encoded); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Wrote detected configuration to %s. Inspect with adpm config --config %s --dist-show.\n", output, output)
	return nil
}

// Publish a complete new file without replacing an existing configuration.
func writeNewConfig(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".adpm-config-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Link(f.Name(), path); err != nil {
		return fmt.Errorf("create configuration (existing files are never overwritten): %w", err)
	}
	return nil
}

func verifyDefaults(doc map[string]interface{}) error {
	raw, exists := doc["defaults"]
	if !exists {
		return nil
	}
	defaults, ok := raw.(map[string]interface{})
	if !ok {
		return fmt.Errorf("defaults must be a mapping")
	}
	for name, raw := range defaults {
		settings, ok := raw.(map[string]interface{})
		if !ok {
			return fmt.Errorf("defaults.%s must be a mapping", name)
		}
		var commands []*cobra.Command
		var visit func(*cobra.Command)
		visit = func(c *cobra.Command) {
			if c.Name() == name {
				commands = append(commands, c)
			}
			for _, child := range c.Commands() {
				visit(child)
			}
		}
		visit(rootCmd)
		if len(commands) == 0 {
			return fmt.Errorf("unknown defaults command %s", name)
		}
		for key, value := range settings {
			var found bool
			for _, c := range commands {
				flag := c.Flags().Lookup(strings.ReplaceAll(key, "_", "-"))
				if flag == nil {
					continue
				}
				found = true
				if err := verifyFlagValue(flag, value); err != nil {
					return fmt.Errorf("defaults.%s.%s: %w", name, key, err)
				}
			}
			if !found {
				return fmt.Errorf("unknown default %s.%s", name, key)
			}
		}
	}
	return nil
}

func verifyFlagValue(flag *pflag.Flag, value interface{}) error {
	text := fmt.Sprint(value)
	switch flag.Value.Type() {
	case "bool":
		_, err := strconv.ParseBool(text)
		return err
	case "duration":
		_, err := time.ParseDuration(text)
		return err
	case "int":
		_, err := strconv.ParseInt(text, 0, strconv.IntSize)
		return err
	case "int64":
		_, err := strconv.ParseInt(text, 0, 64)
		return err
	case "uint64":
		_, err := strconv.ParseUint(text, 0, 64)
		return err
	case "string":
		if _, ok := value.(string); !ok {
			return fmt.Errorf("must be a string")
		}
	case "stringArray", "stringSlice":
		if values, ok := value.([]interface{}); ok {
			for _, v := range values {
				if _, ok := v.(string); !ok {
					return fmt.Errorf("must contain strings")
				}
			}
		} else if _, ok := value.(string); !ok {
			return fmt.Errorf("must be a string or list of strings")
		}
	default:
		return fmt.Errorf("verification unsupported for flag type %s", flag.Value.Type())
	}
	return nil
}
