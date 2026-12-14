package cmd

import (
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/afterdarksys/adpm/internal/advisory"
	"github.com/afterdarksys/adpm/internal/build"
	"github.com/spf13/cobra"
)

var buildCmd = &cobra.Command{
	Use:   "build",
	Short: "Build an ADPM package",
	RunE: func(cmd *cobra.Command, args []string) error {
		name, _ := cmd.Flags().GetString("name")
		version, _ := cmd.Flags().GetString("version")
		recipe, _ := cmd.Flags().GetString("recipe")
		templatePath, _ := cmd.Flags().GetString("template")
		if templatePath != "" {
			if recipe != "" {
				return fmt.Errorf("--template and --recipe are mutually exclusive")
			}
			r, err := resolveTemplate(cmd, templatePath)
			if err != nil {
				return err
			}
			locked, _ := cmd.Flags().GetString("locked")
			if locked != "" {
				if err := r.CheckLock(locked); err != nil {
					return err
				}
			}
			path, cleanup, err := recipeFile(r)
			if err != nil {
				return err
			}
			defer cleanup()
			recipe = path
		} else if cmd.Flags().Changed("set") || cmd.Flags().Changed("locked") {
			return fmt.Errorf("--set and --locked require --template")
		}
		if recipe == "" && (name == "" || version == "") {
			return fmt.Errorf("--name and --version are required")
		}
		out, _ := cmd.Flags().GetString("output")
		platform, _ := cmd.Flags().GetString("platform")
		strip, _ := cmd.Flags().GetBool("strip")
		compress, _ := cmd.Flags().GetString("compress")
		legacy, _ := cmd.Flags().GetBool("legacy")
		compress, err := build.SelectCompression(compress, cmd.Flags().Changed("compress"), legacy)
		if err != nil {
			return err
		}
		sign, _ := cmd.Flags().GetBool("sign")
		key, _ := cmd.Flags().GetString("key")
		sbom, _ := cmd.Flags().GetBool("generate-sbom")
		detect, _ := cmd.Flags().GetBool("detect-dependencies")
		relocate, _ := cmd.Flags().GetBool("relocate")
		sourceDir, _ := cmd.Flags().GetString("source-dir")
		sourceURL, _ := cmd.Flags().GetString("source-url")
		sourceRef, _ := cmd.Flags().GetString("source-ref")
		payload, _ := cmd.Flags().GetString("payload")
		preinstall, _ := cmd.Flags().GetStringArray("preinstall")
		postinstall, _ := cmd.Flags().GetStringArray("postinstall")
		advisoryName, _ := cmd.Flags().GetString("advisory-name")
		advisoryVersion, _ := cmd.Flags().GetString("advisory-version")
		ecosystem, _ := cmd.Flags().GetString("advisory-ecosystem")
		purl, _ := cmd.Flags().GetString("advisory-purl")
		if ecosystem != "" {
			if advisoryName == "" {
				advisoryName = name
			}
			if advisoryVersion == "" {
				advisoryVersion = version
			}
		}
		identity := advisory.Identity{Name: advisoryName, Version: advisoryVersion, Ecosystem: ecosystem, PURL: purl}
		elfDeps, _ := cmd.Flags().GetBool("elf-dependencies")
		configFiles, _ := cmd.Flags().GetStringArray("config-file")
		noHooks, _ := cmd.Flags().GetBool("no-hooks")
		noRecord, _ := cmd.Flags().GetBool("no-record-build")
		binaries, _ := cmd.Flags().GetStringSlice("binaries")
		libraries, _ := cmd.Flags().GetStringSlice("libraries")
		pythonPkgs, _ := cmd.Flags().GetStringSlice("python")
		dependencies, _ := cmd.Flags().GetStringArray("dependency")
		buildDependencies, _ := cmd.Flags().GetStringArray("build-dependency")
		provides, _ := cmd.Flags().GetStringArray("provides")
		replaces, _ := cmd.Flags().GetStringArray("replaces")
		conflicts, _ := cmd.Flags().GetStringArray("conflicts")
		opts := build.Options{
			Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(),
			Advisory: identity, NoHooks: noHooks, ConfigFiles: configFiles, ELFDependencies: elfDeps,
			BuildDependencies: buildDependencies, Provides: provides, Conflicts: conflicts, Replaces: replaces,
			Payload: payload, Name: name, Version: version, Output: out, Platform: platform, Compress: compress,
			Strip: strip, Sign: sign, SBOM: sbom, Detect: detect, Relocate: relocate,
			Record:                 !noRecord,
			PreinstallAlternatives: preinstall, PostinstallAlternatives: postinstall,
			Key:       key,
			SourceDir: sourceDir, SourceURL: sourceURL, SourceRef: sourceRef,
			Binaries: binaries, Libraries: libraries, Python: pythonPkgs, Dependencies: dependencies,
		}
		if recipe != "" {
			work, _ := cmd.Flags().GetString("work-dir")
			keep, _ := cmd.Flags().GetBool("keep-work")
			timeout, _ := cmd.Flags().GetDuration("build-timeout")
			jobs, _ := cmd.Flags().GetInt("jobs")
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			_, err = build.BuildRecipe(ctx, recipe, build.RecipeOptions{Package: opts, WorkDir: work, KeepWork: keep, Timeout: timeout, Jobs: jobs})
		} else {
			for _, flag := range []string{"work-dir", "keep-work", "build-timeout", "jobs"} {
				if cmd.Flags().Changed(flag) {
					return fmt.Errorf("--%s requires --recipe", flag)
				}
			}
			_, err = build.Build(opts)
		}
		return err
	},
}

func init() {
	rootCmd.AddCommand(buildCmd)
	buildCmd.Flags().String("template", "", "Build from a reusable package template")
	buildCmd.Flags().StringArray("set", nil, "Template parameter NAME=VALUE (repeatable)")
	buildCmd.Flags().String("locked", "", "Require an unchanged template lock")
	buildCmd.Args = cobra.NoArgs
	buildCmd.Flags().String("recipe", "", "Compile and stage source using a YAML build recipe (runs commands on the host)")
	buildCmd.Flags().String("work-dir", "", "Parent directory for a fresh recipe workspace (default: system temporary directory)")
	buildCmd.Flags().Bool("keep-work", false, "Retain recipe workspace for debugging")
	buildCmd.Flags().Duration("build-timeout", time.Hour, "Recipe download/phase timeout")
	buildCmd.Flags().Int("jobs", runtime.NumCPU(), "Parallel job count exposed as JOBS to recipe commands")
	buildCmd.Flags().String("advisory-ecosystem", "", "Exact OSV ecosystem, including distribution release when applicable")
	buildCmd.Flags().String("advisory-name", "", "Upstream advisory package name (defaults to package name with ecosystem)")
	buildCmd.Flags().String("advisory-version", "", "Exact upstream advisory version (defaults to package version with ecosystem)")
	buildCmd.Flags().String("advisory-purl", "", "Versioned upstream package URL; alternative to ecosystem/name")
	buildCmd.Flags().StringArray("build-dependency", nil, "Build-only requirement; recorded, not installed at runtime")
	buildCmd.Flags().StringArray("provides", nil, "Versioned capability NAME=VERSION (repeatable)")
	buildCmd.Flags().StringArray("replaces", nil, "Replace installed package NAME@CONSTRAINT in a resolved transaction (repeatable)")
	buildCmd.Flags().StringArray("conflicts", nil, "Conflicting package or capability NAME@CONSTRAINT (repeatable)")
	buildCmd.Flags().Bool("elf-dependencies", false, "Generate architecture-qualified ELF SONAME and interpreter dependencies from payload")
	buildCmd.Flags().StringArray("config-file", nil, "Configuration path relative to payload, preserved and merged on upgrade (repeatable)")
	buildCmd.Flags().Bool("no-hooks", false, "Build without generated install hooks; refuses explicit install scripts")
	buildCmd.Flags().String("payload", "", "Filesystem tree to package with directory layout preserved")
	buildCmd.Flags().StringArray("preinstall", nil, "Pre-install script (.sash preferred, .sh/.py fallback; repeatable)")
	buildCmd.Flags().StringArray("postinstall", nil, "Post-install script (.sash preferred, .sh/.py fallback; repeatable)")
	buildCmd.Flags().String("name", "", "Package name")
	buildCmd.Flags().String("version", "", "Package version")
	buildCmd.Flags().String("output", "dist", "Output directory")
	buildCmd.Flags().String("platform", "", "Target platform")
	buildCmd.Flags().Bool("strip", false, "Strip debug symbols")
	buildCmd.Flags().String("compress", "zstd", "Compression algorithm (zstd, gzip, xz, bzip2)")
	buildCmd.Flags().BoolP("legacy", "l", false, "Compress with bzip2 instead of zstd")
	buildCmd.Flags().Bool("sign", false, "Sign the archive with an Ed25519 key file, or with GPG when --key is a key id")
	buildCmd.Flags().String("key", "", "Ed25519 private key file, or a GPG key id")
	buildCmd.Flags().Bool("generate-sbom", false, "Generate and embed SBOM in package metadata")
	buildCmd.Flags().Bool("detect-dependencies", false, "Recursively detect and bundle non-system native libraries")
	buildCmd.Flags().Bool("relocate", false, "Rewrite native loader paths (implies --detect-dependencies)")
	buildCmd.Flags().String("source-dir", "", "Source tree used to capture Git provenance")
	buildCmd.Flags().String("source-url", "", "Override the source repository URL")
	buildCmd.Flags().String("source-ref", "", "Override the source revision")
	buildCmd.Flags().Bool("no-record-build", false, "Do not add the archive to the local build ledger")
	buildCmd.Flags().StringSlice("binaries", []string{}, "Binaries to include")
	buildCmd.Flags().StringSlice("libraries", []string{}, "Libraries to include")
	buildCmd.Flags().StringSlice("python", []string{}, "Python packages to include")
	buildCmd.Flags().StringArray("dependency", []string{}, "ADPM dependency (NAME, NAME@CONSTRAINT, or NAME=VERSION; repeatable)")
}
