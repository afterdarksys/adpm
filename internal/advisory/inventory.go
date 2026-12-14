package advisory

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/afterdarksys/adpm/internal/permissions"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/afterdarksys/adpm/internal/archpkg"
	"github.com/afterdarksys/adpm/internal/state"
)

func Inventory(db string) ([]Installed, error) {
	if _, err := os.Stat(db); os.IsNotExist(err) {
		return []Installed{}, nil
	} else if err != nil {
		return nil, err
	}
	if err := permissions.TrustedTree(db); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(db, ".install.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("package transaction active; retry security inventory: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if _, err := os.Stat(filepath.Join(db, "transaction", "journal.json")); err == nil {
		return nil, fmt.Errorf("unfinished package transaction; recover before security inventory")
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	records, err := state.ListInstalled(db)
	if err != nil {
		return nil, err
	}
	result := []Installed{}
	for _, record := range records {
		name, _ := record["name"].(string)
		version, _ := record["version"].(string)
		pkg := Installed{Name: name, Version: version, Source: "adpm"}
		if raw := record["advisory"]; raw != nil {
			data, err := json.Marshal(raw)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(data, &pkg.Identity); err != nil {
				return nil, fmt.Errorf("invalid advisory identity for %s: %w", name, err)
			}
		}
		if pkg.Identity == (Identity{}) && record["arch_package"] != nil {
			data, err := json.Marshal(record["arch_package"])
			if err != nil {
				return nil, err
			}
			var native archpkg.Metadata
			if err := json.Unmarshal(data, &native); err != nil {
				return nil, err
			}
			if name, version := native.One("pkgname"), native.One("pkgver"); name != "" && version != "" {
				pkg.Identity = Identity{Name: name, Version: version, Ecosystem: "Arch Linux"}
			}
		}
		result = append(result, pkg)
		if raw := record["sbom"]; raw != nil {
			var sbom struct {
				Components []struct{ Name, Version, PURL string }
			}
			data, err := json.Marshal(raw)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(data, &sbom); err != nil {
				return nil, err
			}
			for _, comp := range sbom.Components {
				identity := Identity{PURL: comp.PURL, Version: comp.Version}
				path := strings.Split(comp.PURL, "?")[0]
				if strings.LastIndex(path, "@") > strings.LastIndex(path, "/") {
					identity.Version = ""
				}
				result = append(result, Installed{Name: comp.Name, Version: comp.Version, Parent: name, Source: "adpm-sbom", Identity: identity})
			}
		}
	}
	return result, nil
}

type Runner func(context.Context, string, ...string) ([]byte, error)

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// Native reads package metadata through host tools; it never executes binaries
// or install scripts in a target root. Unsupported mappings remain unknown.
func Native(ctx context.Context, root string, runner Runner) ([]Installed, error) {
	if runner == nil {
		runner = run
	}
	if root == "" {
		root = "/"
	}
	anchor, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer anchor.Close()
	file, err := anchor.Open("etc/os-release")
	if err != nil {
		return nil, fmt.Errorf("native security inventory requires Linux os-release: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	file.Close()
	if err != nil {
		return nil, err
	}
	if len(data) > 65536 {
		return nil, fmt.Errorf("oversized os-release")
	}

	release := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "\"") {
			unquoted, e := strconv.Unquote(v)
			if e != nil {
				return nil, e
			}
			v = unquoted
		} else {
			v = strings.Trim(v, "'")
		}
		release[k] = v
	}
	id, version := release["ID"], release["VERSION_ID"]
	result := []Installed{}
	switch id {
	case "debian", "ubuntu":
		ecosystem := "Debian:" + strings.Split(version, ".")[0]
		if id == "ubuntu" {
			ecosystem = "Ubuntu:" + version
			if strings.Contains(release["VERSION"], "LTS") {
				ecosystem += ":LTS"
			}
		}
		if version == "" {
			return nil, fmt.Errorf("native OS release version missing")
		}
		output, err := runner(ctx, "dpkg-query", "--admindir="+filepath.Join(root, "var/lib/dpkg"), "-W", "-f=${db:Status-Status}\t${Package}\t${Version}\t${source:Package}\t${source:Version}\n")
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
			if line == "" {
				continue
			}
			f := strings.Split(line, "\t")
			if len(f) != 5 {
				return nil, fmt.Errorf("invalid dpkg inventory")
			}
			if f[0] != "installed" {
				continue
			}
			source, sourceVersion := f[3], f[4]
			if source == "" {
				source = f[1]
			}
			if sourceVersion == "" {
				sourceVersion = f[2]
			}
			result = append(result, Installed{Name: f[1], Version: f[2], Source: "dpkg", Identity: Identity{Name: source, Version: sourceVersion, Ecosystem: ecosystem}})
		}
	case "rocky", "almalinux", "rhel", "fedora", "centos":
		output, err := runner(ctx, "rpm", "--root", root, "-qa", "--queryformat", "%{NAME}\t%{EPOCHNUM}\t%{VERSION}\t%{RELEASE}\t%{SOURCERPM}\n")
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
			if line == "" {
				continue
			}
			f := strings.Split(line, "\t")
			if len(f) != 5 {
				return nil, fmt.Errorf("invalid RPM inventory")
			}
			evr := f[2] + "-" + f[3]
			if f[1] != "0" && f[1] != "(none)" {
				evr = f[1] + ":" + evr
			}
			p := Installed{Name: f[0], Version: evr, Source: "rpm", Unknown: "vendor product stream/source identity is not mapped"}
			// Only map matching source/binary identities. Split RPMs can have different
			// source versions/epochs and need a richer native adapter.
			source := strings.TrimSuffix(f[4], ".src.rpm")
			suffix := "-" + f[2] + "-" + f[3]
			if version != "" && (id == "rocky" || id == "almalinux") && source == f[0]+suffix {
				eco := "Rocky Linux:"
				if id == "almalinux" {
					eco = "AlmaLinux:"
				}
				p.Identity = Identity{Name: f[0], Version: evr, Ecosystem: eco + strings.Split(version, ".")[0]}
				p.Unknown = ""
			}
			result = append(result, p)
		}
	case "arch":
		output, err := runner(ctx, "pacman", "--root", root, "--dbpath", filepath.Join(root, "var/lib/pacman"), "-Q")
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
			if line == "" {
				continue
			}
			f := strings.Fields(line)
			if len(f) != 2 {
				return nil, fmt.Errorf("invalid pacman inventory")
			}
			result = append(result, Installed{Name: f[0], Version: f[1], Source: "pacman", Identity: Identity{Name: f[0], Version: f[1], Ecosystem: "Arch Linux"}})
		}
	default:
		return nil, fmt.Errorf("native advisory inventory unsupported for OS %q; ADPM package identities remain supported", id)
	}
	return result, nil
}
