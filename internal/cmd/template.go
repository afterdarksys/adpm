package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/afterdarksys/adpm/internal/build"
	"github.com/afterdarksys/adpm/internal/install"
	"github.com/afterdarksys/adpm/internal/state"
	"github.com/afterdarksys/adpm/internal/systembuild"
	"github.com/afterdarksys/adpm/internal/templates"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func templateValues(cmd *cobra.Command) (map[string]string, error) {
	values, _ := cmd.Flags().GetStringArray("set")
	result := map[string]string{}
	for _, item := range values {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("--set requires NAME=VALUE")
		}
		if _, ok := result[key]; ok {
			return nil, fmt.Errorf("duplicate parameter %s", key)
		}
		result[key] = value
	}
	return result, nil
}

func resolveTemplate(cmd *cobra.Command, path string) (templates.Resolved, error) {
	values, err := templateValues(cmd)
	if err != nil {
		return templates.Resolved{}, err
	}
	r, err := templates.Resolve(path, values)
	if err != nil {
		return r, err
	}
	if err = validateTemplate(r); err != nil {
		return r, err
	}
	return r, nil
}

func recipeFile(r templates.Resolved) (string, func(), error) {
	if r.Kind != "package" {
		return "", func() {}, fmt.Errorf("expected a package template")
	}
	data, err := yaml.Marshal(r.Document)
	if err != nil {
		return "", func() {}, err
	}
	f, err := os.CreateTemp("", "adpm-resolved-*.yaml")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { os.Remove(f.Name()) }
	_, err = f.Write(data)
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
	}
	return f.Name(), cleanup, err
}

func validateTemplate(r templates.Resolved) error {
	if r.Kind == "system" {
		_, err := systembuild.Validate(r)
		return err
	}
	path, cleanup, err := recipeFile(r)
	if err != nil {
		return err
	}
	defer cleanup()
	recipe, _, err := build.LoadRecipe(path)
	if err != nil {
		return err
	}
	if _, err = state.EnsureIdentity(recipe.Name, "package"); err != nil {
		return err
	}
	_, err = state.EnsureIdentity(recipe.Version, "version")
	return err
}

func init() {
	command := &cobra.Command{Use: "template", Short: "List, validate, and render reusable build templates"}
	command.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		for _, name := range templates.Names() {
			fmt.Fprintln(cmd.OutOrStdout(), name)
		}
		return nil
	}})
	for _, action := range []string{"render", "validate"} {
		action := action
		child := &cobra.Command{Use: action + " FILE", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			r, err := resolveTemplate(cmd, args[0])
			if err != nil {
				return err
			}
			locked, _ := cmd.Flags().GetString("locked")
			if locked != "" {
				if err = r.CheckLock(locked); err != nil {
					return err
				}
			}
			lockPath, _ := cmd.Flags().GetString("lock")
			if lockPath != "" {
				data, err := json.MarshalIndent(r, "", "  ")
				if err != nil {
					return err
				}
				if err = os.WriteFile(lockPath, append(data, '\n'), 0600); err != nil {
					return err
				}
			}
			if action == "validate" {
				fmt.Fprintln(cmd.OutOrStdout(), "Template is valid.")
				return nil
			}
			data, err := yaml.Marshal(r.Document)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		}}
		child.Flags().StringArray("set", nil, "Template parameter NAME=VALUE (repeatable)")
		child.Flags().String("lock", "", "Write resolved template and input fingerprints as JSON")
		child.Flags().String("locked", "", "Require an unchanged template lock")
		command.AddCommand(child)
	}
	rootCmd.AddCommand(command)
	system := &cobra.Command{Use: "system", Short: "Plan and build root filesystems from system templates"}
	for _, action := range []string{"plan", "build"} {
		action := action
		child := &cobra.Command{Use: action + " FILE", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			r, err := resolveTemplate(cmd, args[0])
			if err != nil {
				return err
			}
			m, err := systembuild.Validate(r)
			if err != nil {
				return err
			}
			repos, err := installRepositories(m.Repositories, effectiveConfig)
			if err != nil {
				return err
			}
			// Lock the concrete configured repository locations as well as the template.
			list := make([]any, len(repos))
			for i, p := range repos {
				list[i] = p
			}
			r.Document["repositories"] = list
			output, _ := cmd.Flags().GetString("output")
			locked, _ := cmd.Flags().GetString("locked")
			verify, _ := cmd.Flags().GetBool("verify-required")
			chroot, _ := cmd.Flags().GetBool("chroot")
			lock, err := systembuild.Run(cmd.Context(), r, systembuild.Options{Output: output, Locked: locked, PlanOnly: action == "plan", Install: install.Options{VerifyRequired: verify, Chroot: chroot, Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr()}})
			if err != nil {
				return err
			}
			if action == "build" {
				fmt.Fprintf(cmd.OutOrStdout(), "Built system root: %s\n", output)
				return nil
			}
			data, err := json.MarshalIndent(lock, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
			if output != "" {
				return os.WriteFile(output, data, 0600)
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		}}
		child.Flags().StringArray("set", nil, "Template parameter NAME=VALUE (repeatable)")
		child.Flags().String("output", "", "New root directory (build) or lockfile (plan; default stdout)")
		child.Flags().String("locked", "", "Require this system lock's inputs and exact packages")
		child.Flags().Bool("verify-required", false, "Require package signatures")
		child.Flags().Bool("chroot", false, "Run package hooks inside the root (Linux, requires root)")
		system.AddCommand(child)
	}
	rootCmd.AddCommand(system)
}
