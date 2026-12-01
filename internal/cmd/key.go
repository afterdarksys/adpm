package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/spf13/cobra"
)

var keyCmd = &cobra.Command{
	Use:   "key",
	Short: "Create Ed25519 signing keys and manage trusted public keys",
}

var keyGenerateCmd = &cobra.Command{
	Use:   "generate",
	Short: "Generate an Ed25519 package signing key",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		out, _ := cmd.Flags().GetString("out")
		comment, _ := cmd.Flags().GetString("comment")
		if out == "" {
			return fmt.Errorf("--out is required")
		}
		key, err := sign.Generate(comment)
		if err != nil {
			return err
		}
		public := publicKeyPath(out)
		if err := sign.WritePrivate(out, key); err != nil {
			return err
		}
		if err := sign.WritePublic(public, key); err != nil {
			return err
		}
		fmt.Printf("key id: %s\nprivate key: %s\npublic key: %s\n", key.ID(), out, public)
		return nil
	},
}

var keyTrustCmd = &cobra.Command{
	Use:   "trust [public-key]",
	Short: "Install a public key into the trusted-key directory",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		system, _ := cmd.Flags().GetBool("system")
		dir, err := trustDestination(system)
		if err != nil {
			return err
		}
		result, err := sign.InstallTrusted(args[0], dir)
		if err != nil {
			return err
		}
		fmt.Printf("trusted %s\npath: %s\n", result.KeyID, result.Path)
		return nil
	},
}

var keyListCmd = &cobra.Command{
	Use:   "list",
	Short: "List trusted Ed25519 public keys",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		system, _ := cmd.Flags().GetBool("system")
		dirs, err := resolveTrustDirs(system)
		if err != nil {
			return err
		}
		keys, err := sign.ListTrusted(dirs)
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			fmt.Println("no trusted keys")
			return nil
		}
		writer := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(writer, "KEY ID\tCOMMENT\tPATH")
		for _, key := range keys {
			fmt.Fprintf(writer, "%s\t%s\t%s\n", key.KeyID, key.Comment, key.Path)
		}
		return writer.Flush()
	},
}

var signCmd = &cobra.Command{
	Use:   "sign [archive]",
	Short: "Sign a package archive with an Ed25519 private key",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		keyPath, _ := cmd.Flags().GetString("key")
		if keyPath == "" {
			return fmt.Errorf("--key is required")
		}
		expires, err := signingExpiry(cmd)
		if err != nil {
			return err
		}
		if err := sign.Sign(args[0], keyPath, "", expires); err != nil {
			return err
		}
		fmt.Printf("signed %s\nsignature: %s\n", args[0], args[0]+sign.SigSuffix)
		return nil
	},
}

var verifyCmd = &cobra.Command{
	Use:   "verify [archive]",
	Short: "Verify a package signature against trusted Ed25519 keys",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		system, _ := cmd.Flags().GetBool("system")
		dirs, err := resolveTrustDirs(system)
		if err != nil {
			return err
		}
		result, err := sign.Verify(args[0], "", dirs, time.Now())
		if err != nil {
			return err
		}
		fmt.Printf("signature ok\nsigner: %s\n", result.KeyID)
		if result.Comment != "" {
			fmt.Printf("comment: %s\n", result.Comment)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(keyCmd, signCmd, verifyCmd)
	keyCmd.AddCommand(keyGenerateCmd, keyTrustCmd, keyListCmd)
	keyGenerateCmd.Flags().String("out", "", "Private key path to create")
	keyGenerateCmd.Flags().String("comment", "", "Single-line label stored with the public key")
	keyTrustCmd.Flags().Bool("system", false, "Install into the system trust directory (/etc/adpm/keys)")
	keyListCmd.Flags().Bool("system", false, "List only system trust directories")
	signCmd.Flags().String("key", "", "Ed25519 private key file")
	signCmd.Flags().String("expires", "", "UTC expiry (RFC3339, for example 2026-12-31T00:00:00Z)")
	verifyCmd.Flags().Bool("system", false, "Use only system trust directories")
}

func publicKeyPath(private string) string {
	if strings.HasSuffix(private, ".json") {
		return strings.TrimSuffix(private, ".json") + ".pub"
	}
	return private + ".pub"
}

func signingExpiry(cmd *cobra.Command) (time.Time, error) {
	value, _ := cmd.Flags().GetString("expires")
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil || parsed.UTC().Format(time.RFC3339) != value {
		return time.Time{}, fmt.Errorf("expires must be UTC RFC3339, for example 2026-12-31T00:00:00Z")
	}
	return parsed, nil
}

func configuredTrustDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	value := expandConfiguredPath(configString(effectiveConfig, "trusted_key_dir"), home)
	if value == "" {
		return "", nil
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("trusted_key_dir must be an absolute path")
	}
	return value, nil
}

func resolveTrustDirs(system bool) ([]string, error) {
	configured, err := configuredTrustDir()
	if err != nil {
		return nil, err
	}
	if system {
		return sign.SystemTrustDirs(configured), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}
	return sign.DefaultTrustDirs(home, configured), nil
}

func trustDestination(system bool) (string, error) {
	if system {
		configured, err := configuredTrustDir()
		if err != nil {
			return "", err
		}
		if configured != "" {
			return configured, nil
		}
		return "/etc/adpm/keys", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".adpm", "keys"), nil
}
