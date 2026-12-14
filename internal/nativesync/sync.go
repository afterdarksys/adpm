// Package nativesync records observations from native package managers separately from ADPM ownership.
package nativesync

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

type Package struct {
	Name        string `json:"name"`
	Epoch       string `json:"epoch"`
	Version     string `json:"version"`
	Release     string `json:"release"`
	Arch        string `json:"arch"`
	InstalledAt string `json:"installed_at"`
}

func (p Package) Key() string { return p.Name + "." + p.Arch }
func (p Package) EVR() string { return p.Epoch + ":" + p.Version + "-" + p.Release }
func (p Package) ID() string  { return p.Key() + "=" + p.EVR() }

type Config struct {
	PacNew    string `json:"pacnew_sha256,omitempty"`
	PacSave   string `json:"pacsave_sha256,omitempty"`
	Package   string `json:"package"`
	Path      string `json:"path"`
	Digest    string `json:"vendor_digest"`
	Algorithm int    `json:"digest_algorithm"`
	Status    string `json:"status"`
	SHA256    string `json:"sha256,omitempty"`
	RPMNew    string `json:"rpmnew_sha256,omitempty"`
	RPMSave   string `json:"rpmsave_sha256,omitempty"`
	Orphaned  bool   `json:"orphaned,omitempty"`
	Error     string `json:"error,omitempty"`
}

type Change struct {
	Package string   `json:"package"`
	Kind    string   `json:"kind"`
	Before  []string `json:"before"`
	After   []string `json:"after"`
}

type Update struct {
	Package    string `json:"package"`
	Available  string `json:"available"`
	Repository string `json:"repository"`
}

type Snapshot struct {
	Source         string    `json:"source,omitempty"`
	Schema         int       `json:"schema"`
	ObservedAt     time.Time `json:"observed_at"`
	Initial        bool      `json:"initial"`
	Packages       []Package `json:"packages"`
	Configs        []Config  `json:"configs"`
	Changes        []Change  `json:"changes"`
	Updates        []Update  `json:"updates"`
	UpdatesChecked bool      `json:"updates_checked"`
	UpdateError    string    `json:"update_error,omitempty"`
}

// Runner keeps subprocess behavior testable; exit 100 is meaningful to DNF/YUM.
type Runner func(context.Context, string, ...string) ([]byte, int, error)

func Run(ctx context.Context, name string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return out, 0, nil
	}
	code := -1
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	return out, code, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
}

func digest(algo int) hash.Hash {
	switch algo {
	case 1:
		return md5.New() // RPM legacy file checksums, not authentication.
	case 2:
		return sha1.New()
	case 8:
		return sha256.New()
	case 9:
		return sha512.New384()
	case 10:
		return sha512.New()
	case 11:
		return sha256.New224()
	default:
		return nil
	}
}

// readRegular never reads device nodes, FIFOs, or final-component symlinks.
func readRegular(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", path)
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, fmt.Errorf("config exceeds 16 MiB: %s", path)
	}
	return data, err
}

func sha(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

func Inspect(c Config) Config { return inspect(c, RPMCompanions) }

func inspect(c Config, companions Companions) Config {
	c.Status, c.SHA256, c.RPMNew, c.RPMSave, c.PacNew, c.PacSave, c.Error = "", "", "", "", "", "", ""
	data, err := readRegular(c.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		c.Status = "missing"
	case err != nil:
		c.Status, c.Error = "unreadable", err.Error()
	default:
		c.SHA256 = sha(data)
		h := digest(c.Algorithm)
		if c.Orphaned {
			c.Status = "orphaned"
		} else if h == nil || c.Digest == "" {
			c.Status = "unverifiable"
		} else {
			h.Write(data)
			c.Status = "modified"
			if strings.EqualFold(hex.EncodeToString(h.Sum(nil)), c.Digest) {
				c.Status = "unchanged"
			}
		}
	}
	newDigest, saveDigest := &c.RPMNew, &c.RPMSave
	if companions == PacmanCompanions {
		newDigest, saveDigest = &c.PacNew, &c.PacSave
	}
	for _, variant := range []struct {
		suffix string
		target *string
	}{{companions.New, newDigest}, {companions.Save, saveDigest}} {
		data, err := readRegular(c.Path + variant.suffix)
		if err == nil {
			*variant.target = sha(data)
		} else if !errors.Is(err, os.ErrNotExist) {
			c.Error += " " + err.Error()
		}
	}
	return c
}

func Changes(before, after []Package, initial bool) []Change {
	group := func(packages []Package) map[string][]string {
		m := map[string][]string{}
		for _, p := range packages {
			m[p.Key()] = append(m[p.Key()], p.EVR()+"@"+p.InstalledAt)
		}
		for _, v := range m {
			sort.Strings(v)
		}
		return m
	}
	a, b := group(before), group(after)
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	result := []Change{}
	for k := range keys {
		if strings.Join(a[k], ",") == strings.Join(b[k], ",") {
			continue
		}
		kind := "changed"
		if len(a[k]) == 0 {
			kind = "installed"
			if initial {
				kind = "discovered"
			}
		} else if len(b[k]) == 0 {
			kind = "removed"
		}
		result = append(result, Change{k, kind, a[k], b[k]})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Package < result[j].Package })
	return result
}

// Load returns only the last observation; it does not query the host.
func Load(db string, backend Backend) (*Snapshot, error) {
	data, err := os.ReadFile(filepath.Join(db, backend.Name, "snapshot.json"))
	if err != nil {
		return nil, err
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("invalid native snapshot: %w", err)
	}
	if s.Schema != 1 {
		return nil, fmt.Errorf("unsupported native snapshot schema %d", s.Schema)
	}
	return &s, nil
}

// Sync serializes observations and atomically replaces the previous snapshot.
// Failed RPM queries never erase the baseline. Update failures are explicit and
// do not prevent recording successfully observed package/configuration changes.
func Sync(ctx context.Context, db string, updates bool, runner Runner, backend Backend) (*Snapshot, error) {
	if backend.Name != "rpm" && backend.Name != "pacman" {
		return nil, fmt.Errorf("unsupported native backend")
	}
	if runner == nil {
		runner = Run
	}
	dir := filepath.Join(db, backend.Name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("native synchronization already running: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	old, err := Load(db, backend)
	initial := errors.Is(err, os.ErrNotExist)
	if err != nil && !initial {
		return nil, err
	}
	if old == nil {
		old = &Snapshot{}
	}
	if !initial && old.Source != backend.Source {
		return nil, fmt.Errorf("native database source differs from snapshot; use a separate ADPM database")
	}
	packages, configs, fingerprint, err := backend.Read(ctx, runner)
	if err != nil {
		return nil, err
	}
	paths := map[string]bool{}
	for _, c := range configs {
		paths[c.Path] = true
	}
	for _, c := range old.Configs {
		if !paths[c.Path] {
			c.Orphaned = true
			configs = append(configs, c)
			paths[c.Path] = true
		}
	}
	observed := []Config{}
	for _, c := range configs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c = inspect(c, backend.Companions)
		if c.Orphaned && c.Status == "missing" && c.RPMNew == "" && c.RPMSave == "" && c.PacNew == "" && c.PacSave == "" && c.Error == "" {
			continue
		}
		observed = append(observed, c)
	}
	// Reject a mixed observation if a native transaction changed RPM metadata.
	_, _, confirm, err := backend.Read(ctx, runner)
	if err != nil {
		return nil, err
	}
	if confirm != fingerprint {
		return nil, fmt.Errorf("native database changed during synchronization; retry after the transaction completes")
	}
	s := &Snapshot{Schema: 1, Source: backend.Source, ObservedAt: time.Now().UTC(), Initial: initial, Packages: packages, Configs: observed, Changes: Changes(old.Packages, packages, initial), Updates: []Update{}}
	var updateErr error
	if updates {
		s.Updates, updateErr = backend.Updates(ctx, runner, packages)
		s.UpdatesChecked = updateErr == nil
		if updateErr != nil {
			s.UpdateError = updateErr.Error()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	encoded, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".snapshot-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(encoded, '\n')); err != nil {
		f.Close()
		return nil, err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, "snapshot.json")); err != nil {
		return nil, err
	}
	return s, updateErr
}

// Backend supplies native inventory and update semantics to the common journal.
type Backend struct {
	Name       string
	Source     string
	Companions Companions
	Read       func(context.Context, Runner) ([]Package, []Config, string, error)
	Updates    func(context.Context, Runner, []Package) ([]Update, error)
}
type Companions struct{ New, Save string }

var RPMCompanions = Companions{".rpmnew", ".rpmsave"}
var PacmanCompanions = Companions{".pacnew", ".pacsave"}
