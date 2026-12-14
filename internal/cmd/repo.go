package cmd

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/spf13/cobra"
)

type PackageEntry struct {
	Name         string                 `json:"name"`
	Version      string                 `json:"version"`
	Architecture string                 `json:"architecture"`
	DistPath     string                 `json:"dist_path"`
	SHA256       string                 `json:"sha256"`
	BuiltAt      string                 `json:"built_at,omitempty"`
	ScannedAt    string                 `json:"scanned_at,omitempty"`
	CheckedAt    string                 `json:"checked_at"`
	Signature    string                 `json:"signature,omitempty"`
	Metadata     map[string]interface{} `json:"metadata"`
}

type CatalogIndex struct {
	Version     uint64         `json:"version,omitempty"`
	Repository  string         `json:"repository"`
	GeneratedAt string         `json:"generated_at"`
	Packages    []PackageEntry `json:"packages"`
}

var repoCmd = &cobra.Command{
	Use:   "repo",
	Short: "Manage package repositories and catalogs",
}

var generateRepoCmd = &cobra.Command{
	Use:   "generate [directory]",
	Short: "Generate an index.json catalog for a directory of ADPM packages",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		targetDir, err := filepath.Abs(args[0])
		if err != nil {
			fmt.Printf("Error: Invalid directory path: %v\n", err)
			exitCommand(1)
		}

		if info, err := os.Stat(targetDir); err != nil || !info.IsDir() {
			fmt.Printf("Error: %s is not a valid directory\n", targetDir)
			exitCommand(1)
		}

		repoName, _ := cmd.Flags().GetString("name")
		signIndex, _ := cmd.Flags().GetBool("sign")
		key, _ := cmd.Flags().GetString("key")
		expires, err := signingExpiry(cmd)
		if err != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), err)
			exitCommand(1)
		}
		if !expires.IsZero() && !signIndex {
			fmt.Fprintln(cmd.ErrOrStderr(), "--expires requires --sign")
			exitCommand(1)
		}

		fmt.Printf("Scanning directory for ADPM packages: %s\n", targetDir)

		files, err := os.ReadDir(targetDir)
		if err != nil {
			fmt.Printf("Error reading directory: %v\n", err)
			exitCommand(1)
		}

		version, _ := cmd.Flags().GetUint64("catalog-version")
		catalog := CatalogIndex{
			Version:     version,
			Repository:  repoName,
			GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			Packages:    make([]PackageEntry, 0),
		}

		for _, file := range files {
			if file.IsDir() {
				continue
			}

			// Looking for valid ADPM archive extensions
			ext := filepath.Ext(file.Name())
			if ext != ".adpm" && ext != ".bz2" && ext != ".xz" && ext != ".gz" {
				continue
			}

			// We shouldn't process detached signatures directly
			if ext == ".asc" || ext == ".sha256" {
				continue
			}

			pkgPath := filepath.Join(targetDir, file.Name())
			fmt.Printf("  Processing %s...\n", file.Name())

			entry := processPackage(pkgPath)
			if entry != nil {
				catalog.Packages = append(catalog.Packages, *entry)
			}
		}

		fmt.Printf("Found %d valid packages. Writing index...\n", len(catalog.Packages))

		indexPath := filepath.Join(targetDir, "index.json")

		catalogBytes, err := json.MarshalIndent(catalog, "", "  ")
		if err != nil {
			fmt.Printf("Error generating JSON: %v\n", err)
			exitCommand(1)
		}

		if err := os.WriteFile(indexPath, catalogBytes, 0644); err != nil {
			fmt.Printf("Error writing index.json: %v\n", err)
			exitCommand(1)
		}

		fmt.Printf("✓ Created repository catalog: %s\n", indexPath)

		if signIndex {
			if err := signCatalog(indexPath, key, expires); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Catalog signing failed: %v\n", err)
				exitCommand(1)
			}
			fmt.Println("✓ Signed repository catalog")
		}

		fmt.Println("Repository generation complete!")
	},
}

func signCatalog(indexPath, key string, expires time.Time) error {
	info, err := os.Stat(key)
	if (err == nil && info.Mode().IsRegular()) || strings.ContainsAny(key, "/\\") || strings.HasSuffix(key, ".json") {
		return sign.Sign(indexPath, key, "", expires)
	}
	if !expires.IsZero() {
		return fmt.Errorf("catalog expiry requires an Ed25519 private key file")
	}
	args := []string{"--batch", "--yes", "--detach-sign", "--armor"}
	if key != "" {
		args = append(args, "--default-key", key)
	}
	args = append(args, indexPath)
	command := exec.Command("gpg", args...)
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	return command.Run()
}

func processPackage(archivePath string) *PackageEntry {
	// Calculate SHA256 of the archive
	file, err := os.Open(archivePath)
	if err != nil {
		fmt.Printf("    Warning: Could not open file for hashing: %v\n", err)
		return nil
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		fmt.Printf("    Warning: Failed to hash file: %v\n", err)
		return nil
	}
	sha256sum := fmt.Sprintf("%x", hash.Sum(nil))

	// Extract META.json
	tempDir, err := os.MkdirTemp("", "adpm_repo_ext_")
	if err != nil {
		fmt.Printf("    Warning: Temp dir failed: %v\n", err)
		return nil
	}
	defer os.RemoveAll(tempDir)

	if err := pkgarchive.ExtractAuto(archivePath, tempDir); err != nil {
		fmt.Printf("    Warning: Could not safely extract package: %v\n", err)
		return nil
	}

	metaPath := filepath.Join(tempDir, "META.json")
	if _, err := os.Stat(metaPath); err != nil {
		fmt.Printf("    Warning: Packages missing META.json. Skipping.\n")
		return nil
	}

	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		return nil
	}

	var metaMap map[string]interface{}
	if err := json.Unmarshal(metaBytes, &metaMap); err != nil {
		fmt.Printf("    Warning: Malformed META.json. Skipping.\n")
		return nil
	}

	// Build the entry
	entry := &PackageEntry{
		DistPath:  filepath.Base(archivePath),
		SHA256:    sha256sum,
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
		Metadata:  metaMap,
	}

	if name, ok := metaMap["name"].(string); ok {
		entry.Name = name
	}
	if version, ok := metaMap["version"].(string); ok {
		entry.Version = version
	}
	if arch, ok := metaMap["target_platform"].(string); ok {
		entry.Architecture = arch
	}

	for _, suffix := range []string{sign.SigSuffix, ".asc"} {
		sigPath := archivePath + suffix
		if _, err := os.Stat(sigPath); err == nil {
			entry.Signature = filepath.Base(sigPath)
			break
		}
	}

	// Example hook for extracting timestamps if they exist in metadata
	// Currently ADPM doesn't inject built_at natively, but we could shim it
	// For now we leave ScannedAt and BuiltAt empty unless injected elsewhere

	return entry
}

var searchRepoCmd = &cobra.Command{
	Use:   "search [directory-or-index.json]",
	Short: "Search a repository's index.json for packages",
	Long: `Search a repository catalog generated by 'adpm repo generate'.

Accepts either the repository directory (index.json is read from inside it)
or a direct path to an index.json file.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		target, err := filepath.Abs(args[0])
		if err != nil {
			fmt.Printf("Error: Invalid path: %v\n", err)
			exitCommand(1)
		}

		indexPath := target
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			indexPath = filepath.Join(target, "index.json")
		}

		catalogBytes, err := os.ReadFile(indexPath)
		if err != nil {
			fmt.Printf("Error: Cannot read index (%s): %v\n", indexPath, err)
			fmt.Println("Hint: run 'adpm repo generate <directory>' first.")
			exitCommand(1)
		}

		var catalog CatalogIndex
		if err := json.Unmarshal(catalogBytes, &catalog); err != nil {
			fmt.Printf("Error: Malformed index.json: %v\n", err)
			exitCommand(1)
		}

		nameFilter, _ := cmd.Flags().GetString("name")
		versionFilter, _ := cmd.Flags().GetString("version")
		archFilter, _ := cmd.Flags().GetString("arch")
		asJSON, _ := cmd.Flags().GetBool("json")

		lowerName := strings.ToLower(nameFilter)
		lowerArch := strings.ToLower(archFilter)

		matches := make([]PackageEntry, 0)
		for _, pkg := range catalog.Packages {
			if lowerName != "" && !strings.Contains(strings.ToLower(pkg.Name), lowerName) {
				continue
			}
			if versionFilter != "" && pkg.Version != versionFilter {
				continue
			}
			if lowerArch != "" && strings.ToLower(pkg.Architecture) != lowerArch {
				continue
			}
			matches = append(matches, pkg)
		}

		if asJSON {
			out, err := json.MarshalIndent(matches, "", "  ")
			if err != nil {
				fmt.Printf("Error: Cannot encode results: %v\n", err)
				exitCommand(1)
			}
			fmt.Println(string(out))
			return
		}

		if len(matches) == 0 {
			fmt.Println("No packages matched.")
			return
		}

		w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tVERSION\tARCH\tSHA256\tSIGNED")
		for _, pkg := range matches {
			sha := pkg.SHA256
			if len(sha) > 12 {
				sha = sha[:12]
			}
			signed := "no"
			if pkg.Signature != "" {
				signed = "yes"
			}
			arch := pkg.Architecture
			if arch == "" {
				arch = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", pkg.Name, pkg.Version, arch, sha, signed)
		}
		w.Flush()
		fmt.Printf("\n%d package(s) matched (of %d in catalog).\n", len(matches), len(catalog.Packages))
	},
}

func init() {
	rootCmd.AddCommand(repoCmd)
	repoCmd.AddCommand(generateRepoCmd)
	repoCmd.AddCommand(searchRepoCmd)

	generateRepoCmd.Flags().Uint64("catalog-version", 0, "Monotonically increasing catalog version (required by strict policy)")
	generateRepoCmd.Flags().String("name", "Local ADPM Repository", "Display name for the repository index")
	generateRepoCmd.Flags().Bool("sign", false, "Sign index.json with an Ed25519 key file or GPG key ID")
	generateRepoCmd.Flags().String("key", "", "Ed25519 private key file or GPG key ID")
	generateRepoCmd.Flags().String("expires", "", "UTC RFC3339 signature expiry (required for remote catalogs)")

	searchRepoCmd.Flags().String("name", "", "Filter by package name (case-insensitive substring match)")
	searchRepoCmd.Flags().String("version", "", "Filter by exact version")
	searchRepoCmd.Flags().String("arch", "", "Filter by exact architecture")
	searchRepoCmd.Flags().Bool("json", false, "Output matches as JSON")
}
