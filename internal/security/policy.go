// Package security loads administrator policy independently of user configuration.
package security

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
)

const PolicyPath = "/etc/adpm/security.json"

type Policy struct {
	Version               int                 `json:"version"`
	RequireSignatures     bool                `json:"require_signatures"`
	DenyHooks             bool                `json:"deny_hooks"`
	RequireScan           bool                `json:"require_scan"`
	Scanner               string              `json:"scanner"`
	DenyLocal             bool                `json:"deny_local"`
	RequireCatalogVersion bool                `json:"require_catalog_version"`
	Repositories          map[string][]string `json:"repositories"`
}

// LoadSystem has deliberately no environment or CLI override.
func LoadSystem() (Policy, error) {
	if _, err := os.Lstat(PolicyPath); os.IsNotExist(err) {
		return Policy{}, nil
	} else if err != nil {
		return Policy{}, err
	}
	if err := RootOwned(PolicyPath); err != nil {
		return Policy{}, err
	}
	f, err := os.Open(PolicyPath)
	if err != nil {
		return Policy{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return Policy{}, err
	}
	return Parse(data)
}

func Parse(data []byte) (Policy, error) {
	var p Policy
	if len(data) > 65536 {
		return p, fmt.Errorf("security policy exceeds 64 KiB")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, fmt.Errorf("security policy: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return p, fmt.Errorf("security policy has trailing data")
	}
	if p.Version != 1 {
		return p, fmt.Errorf("security policy requires version 1")
	}
	if p.RequireScan && !filepath.IsAbs(p.Scanner) {
		return p, fmt.Errorf("required scanner must be an absolute administrator-owned path")
	}
	for source, keys := range p.Repositories {
		u, e := url.Parse(source)
		if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return p, fmt.Errorf("invalid policy repository URL: %s", source)
		}

		if len(keys) == 0 {
			return p, fmt.Errorf("repository %s requires signing keys", source)
		}
		for _, key := range keys {
			b, e := hex.DecodeString(key)
			if e != nil || len(b) != 32 {
				return p, fmt.Errorf("invalid repository key ID")
			}
		}
	}
	return p, nil
}

// RootOwned validates the resolved path and every ancestor. This permits OS
// alias /etc -> /private/etc, but refuses other symlinks and writable ancestors.
func RootOwned(path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	for _, start := range []string{filepath.Clean(path), resolved} {
		for p := start; ; p = filepath.Dir(p) {
			info, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 && p != "/etc" {
				return fmt.Errorf("security policy refuses symlink: %s", p)
			}
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !ok || stat.Uid != 0 || (info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0022 != 0) {
				return fmt.Errorf("security policy requires root-owned, non-writable path: %s", p)
			}
			if p == filepath.Dir(p) {
				break
			}
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("expected regular file: %s", path)
	}
	return nil
}
