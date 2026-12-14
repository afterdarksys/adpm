package config

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Distribution is an imported observation, not an instruction to change native
// package-manager configuration or use native repositories as ADPM catalogs.
type Distribution struct {
	DetectedAt string               `yaml:"detected_at"`
	OS         string               `yaml:"os"`
	ID         string               `yaml:"id"`
	Version    string               `yaml:"version,omitempty"`
	IDLike     string               `yaml:"id_like,omitempty"`
	Family     string               `yaml:"family"`
	Backend    string               `yaml:"backend"`
	Sources    []DistributionSource `yaml:"sources"`
	Notes      []string             `yaml:"notes"`
}

type DistributionSource struct {
	Path    string `yaml:"path"`
	SHA256  string `yaml:"sha256"`
	Purpose string `yaml:"purpose"`
}

// DetectDistribution reads bounded local files only; no shell or package manager
// runs. root and hostOS are explicit to support tests and image inspection.
func DetectDistribution(root, hostOS string) (Distribution, error) {
	d := Distribution{DetectedAt: time.Now().UTC().Format(time.RFC3339), OS: hostOS, ID: hostOS, Family: "unknown", Backend: "unknown", Sources: []DistributionSource{}, Notes: []string{}}
	read := func(path, purpose string) ([]byte, error) {
		f, err := os.Open(filepath.Join(root, strings.TrimPrefix(path, "/")))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() > maxConfigSize {
			return nil, fmt.Errorf("invalid or oversized distribution source %s", path)
		}
		data, err := io.ReadAll(io.LimitReader(f, maxConfigSize+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxConfigSize {
			return nil, fmt.Errorf("oversized distribution source %s", path)
		}
		d.Sources = append(d.Sources, DistributionSource{path, fmt.Sprintf("%x", sha256.Sum256(data)), purpose})
		return data, nil
	}
	if hostOS == "linux" {
		data, err := read("/etc/os-release", "distribution identity")
		if os.IsNotExist(err) {
			data, err = read("/usr/lib/os-release", "distribution identity")
		}
		if err != nil && !os.IsNotExist(err) {
			return d, err
		}
		if err != nil {
			d.Notes = append(d.Notes, "No os-release file found; distribution family is unknown.")
		} else {
			fields, err := parseOSRelease(data)
			if err != nil {
				return d, err
			}
			if fields["ID"] != "" {
				d.ID = fields["ID"]
			}
			d.Version, d.IDLike = fields["VERSION_ID"], fields["ID_LIKE"]
			for _, id := range append([]string{d.ID}, strings.Fields(d.IDLike)...) {
				switch id {
				case "rhel", "fedora", "centos", "rocky", "almalinux", "ol", "amzn":
					d.Family, d.Backend = "redhat", "dnf/yum"
				case "debian", "ubuntu", "linuxmint":
					d.Family, d.Backend = "debian", "apt"
				case "arch", "manjaro":
					d.Family, d.Backend = "arch", "pacman"
				case "alpine":
					d.Family, d.Backend = "alpine", "apk"
				}
				if d.Family != "unknown" {
					break
				}
			}
		}
	} else if hostOS == "darwin" {
		d.ID, d.Family, d.Backend = "macos", "macos", "brew"
		d.Notes = append(d.Notes, "Homebrew is a possible backend; availability is not asserted.")
	}
	patterns := map[string][]string{
		"redhat": {"/etc/dnf/dnf.conf", "/etc/yum.conf", "/etc/yum.repos.d/*.repo"},
		"debian": {"/etc/apt/sources.list", "/etc/apt/sources.list.d/*.list", "/etc/apt/sources.list.d/*.sources"},
		"arch":   {"/etc/pacman.conf", "/etc/pacman.d/mirrorlist"},
		"alpine": {"/etc/apk/repositories"},
	}
	seen := map[string]bool{}
	for _, pattern := range patterns[d.Family] {
		matches, err := filepath.Glob(filepath.Join(root, strings.TrimPrefix(pattern, "/")))
		if err != nil {
			return d, err
		}
		sort.Strings(matches)
		for _, match := range matches {
			rel, err := filepath.Rel(root, match)
			if err != nil {
				return d, err
			}
			path := "/" + filepath.ToSlash(rel)
			if seen[path] {
				continue
			}
			seen[path] = true
			if len(seen) > 256 {
				return d, fmt.Errorf("too many native configuration sources")
			}
			if _, err := read(path, "native configuration inventory (not an ADPM catalog)"); err != nil {
				return d, err
			}
		}
	}
	d.Notes = append(d.Notes, "Native source paths and hashes are imported for provenance only; native URLs, credentials, signing keys, and package databases are not imported as ADPM settings.")
	return d, nil
}

func parseOSRelease(data []byte) (map[string]string, error) {
	result := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("os-release line %d lacks '='", i+1)
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if strings.HasPrefix(value, "'") {
			if len(value) < 2 || !strings.HasSuffix(value, "'") {
				return nil, fmt.Errorf("invalid os-release quoting on line %d", i+1)
			}
			value = value[1 : len(value)-1]
		} else if strings.HasPrefix(value, "\"") {
			// os-release uses shell-style quoting; handle escaped shell metacharacters
			// as literal bytes without expansion or command substitution.
			value = strings.ReplaceAll(value, `\$`, `$`)
			value = strings.ReplaceAll(value, "\\`", "`")
			decoded, err := strconv.Unquote(value)
			if err != nil {
				return nil, fmt.Errorf("invalid os-release quoting on line %d", i+1)
			}
			value = decoded
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			return nil, fmt.Errorf("invalid os-release value")
		}
		result[key] = value
	}
	return result, nil
}
