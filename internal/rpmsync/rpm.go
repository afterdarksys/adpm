// Package rpmsync observes native RPM packages using the shared synchronization engine.
package rpmsync

import (
	"context"
	"fmt"
	"github.com/afterdarksys/adpm/internal/nativesync"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Package = nativesync.Package
type Config = nativesync.Config
type Change = nativesync.Change
type Update = nativesync.Update
type Snapshot = nativesync.Snapshot
type Runner = nativesync.Runner

var Run = nativesync.Run

func Backend() nativesync.Backend {
	return nativesync.Backend{Name: "rpm", Companions: nativesync.RPMCompanions, Read: func(ctx context.Context, runner Runner) ([]Package, []Config, string, error) {
		data, _, err := runner(ctx, "rpm", "-qa", "--queryformat", query)
		if err != nil {
			return nil, nil, "", err
		}
		packages, configs, err := parse(data)
		return packages, configs, string(data), err
	}, Updates: checkUpdates}
}
func Load(db string) (*Snapshot, error) { return nativesync.Load(db, Backend()) }
func Sync(ctx context.Context, db string, updates bool, runner Runner) (*Snapshot, error) {
	return nativesync.Sync(ctx, db, updates, runner, Backend())
}

// One query associates each file with its exact package, including installonly
// packages and multilib. Tabs/newlines in metadata are rejected by the parser.
const query = "P\t%{NAME}\t%{EPOCHNUM}\t%{VERSION}\t%{RELEASE}\t%{ARCH}\t%{INSTALLTIME}\t%|FILEDIGESTALGO?{%{FILEDIGESTALGO}}:{1}|\n[F\t%{FILENAMES}\t%{FILEFLAGS}\t%{FILEDIGESTS}\n]"

func parse(data []byte) ([]Package, []Config, error) {
	packages := []Package{}
	configs := []Config{}
	var current Package
	algorithm := 0
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" && len(data) == 0 {
			break
		}
		f := strings.Split(line, "\t")
		switch {
		case len(f) == 8 && f[0] == "P":
			for _, v := range f[1:7] {
				if v == "" || strings.ContainsAny(v, " /\r\x00") {
					return nil, nil, fmt.Errorf("invalid RPM package metadata")
				}
			}
			current = Package{f[1], f[2], f[3], f[4], f[5], f[6]}
			var err error
			algorithm, err = strconv.Atoi(f[7])
			if err != nil {
				return nil, nil, fmt.Errorf("invalid RPM digest algorithm: %w", err)
			}
			packages = append(packages, current)
		case len(f) == 4 && f[0] == "F" && current.Name != "":
			flags, err := strconv.ParseUint(f[2], 10, 64)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid RPM file flags: %w", err)
			}
			if flags&1 == 0 {
				continue
			}
			if !filepath.IsAbs(f[1]) || filepath.Clean(f[1]) != f[1] || strings.ContainsAny(f[1], "\r\x00") {
				return nil, nil, fmt.Errorf("invalid RPM config path")
			}
			configs = append(configs, Config{Package: current.ID(), Path: f[1], Digest: f[3], Algorithm: algorithm})
		default:
			return nil, nil, fmt.Errorf("unrecognized RPM query output")
		}
	}
	sort.Slice(packages, func(i, j int) bool { return packages[i].ID() < packages[j].ID() })
	sort.Slice(configs, func(i, j int) bool { return configs[i].Path+configs[i].Package < configs[j].Path+configs[j].Package })
	return packages, configs, nil
}

func checkUpdates(ctx context.Context, runner Runner, packages []Package) ([]Update, error) {
	backend := ""
	for _, name := range []string{"dnf", "yum"} {
		if _, err := exec.LookPath(name); err == nil {
			backend = name
			break
		}
	}
	if backend == "" {
		return nil, fmt.Errorf("DNF or YUM is required to check RPM updates")
	}
	out, code, err := runner(ctx, backend, "-q", "check-update")
	if code != 0 && code != 100 {
		return nil, fmt.Errorf("check RPM updates: %w", err)
	}
	known := map[string]bool{}
	for _, p := range packages {
		known[p.Key()] = true
	}
	updates := []Update{}
	pending := ""
	for _, line := range strings.Split(string(out), "\n") {
		// DNF/YUM may wrap long names. Their obsoletes section is not a
		// normal update list: its indented rows describe installed packages.
		if strings.HasPrefix(strings.TrimSpace(line), "Obsoleting") {
			break
		}
		f := strings.Fields(line)
		if len(f) == 1 && known[f[0]] {
			pending = f[0]
			continue
		}
		if pending != "" && len(f) == 2 {
			f = append([]string{pending}, f...)
		}
		pending = ""
		if len(f) == 3 && known[f[0]] {
			updates = append(updates, Update{f[0], f[1], f[2]})
		}
	}
	sort.Slice(updates, func(i, j int) bool { return updates[i].Package < updates[j].Package })
	if code == 100 && len(updates) == 0 {
		return nil, fmt.Errorf("DNF/YUM reported updates but output could not be associated with installed packages")
	}
	return updates, nil
}
