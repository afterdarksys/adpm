// Package install owns the ADPM install, upgrade, rollback, and removal flow.
//
// Threats: archive path escape, checksum substitution, a missing required
// signature, an Ed25519 signature from an untrusted key, and one package
// overwriting another's files. This package reuses the safe extractor,
// compares checksums in constant time, verifies Ed25519 signatures, and calls
// gpg for detached signatures. Package lifecycle scripts execute with the installer's privileges;
// their side effects are not sandboxed or rolled back.
package install

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/afterdarksys/adpm/internal/permissions"
	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/resolve"
	"github.com/afterdarksys/adpm/internal/security"
	"github.com/afterdarksys/adpm/internal/sign"
	"github.com/afterdarksys/adpm/internal/state"
)

// Options selects one lifecycle operation. Empty DB and Prefix follow
// ADPM_DB, ADPM_PREFIX, configuration already exported into those variables,
// then the user defaults.
type Options struct {
	policy         security.Policy
	configs        *configPlan
	unpacked       bool
	configured     bool
	checkpoint     func(string)
	Root           string
	TargetPlatform string
	Chroot         bool
	DB             string
	Prefix         string
	System         bool
	Verify         bool
	VerifyRequired bool
	TrustDirs      []string
	Offline        bool
	Context        context.Context
	RepositoryHTTP *http.Client
	Stdout         io.Writer
	Stderr         io.Writer
	// ExpectedPlan pins a fresh-root resolution to a previously reviewed package set.
	// A non-nil empty slice requires an empty plan.
	ExpectedPlan []resolve.Package
}

func (o Options) out() io.Writer {
	if o.Stdout != nil {
		return o.Stdout
	}
	return os.Stdout
}

func (o Options) errOut() io.Writer {
	if o.Stderr != nil {
		return o.Stderr
	}
	return os.Stderr
}

func (o Options) paths() (db, prefix string, err error) {
	db, prefix, err = o.rawPaths()
	if err != nil {
		return
	}
	db, err = filepath.Abs(db)
	if err != nil {
		return
	}
	prefix, err = filepath.Abs(prefix)
	return
}

func (o Options) rawPaths() (db, prefix string, err error) {
	if o.Root != "" {
		return o.rootPaths()
	}
	if o.Chroot || o.TargetPlatform != "" {
		return "", "", fmt.Errorf("--chroot and --platform require --root")
	}
	if o.System {
		if os.Geteuid() != 0 {
			return "", "", fmt.Errorf("--system requires root privileges")
		}
		return "/var/lib/adpm", "/usr/local", nil
	}
	db, err = state.DatabasePath(o.DB)
	if err != nil {
		return "", "", err
	}
	if o.Prefix != "" {
		return db, o.Prefix, nil
	}
	prefix, err = state.PrefixPath()
	return db, prefix, err
}

// Platform returns the ADPM platform name for this host.
func Platform() (string, error) {
	switch runtime.GOOS + "-" + runtime.GOARCH {
	case "darwin-arm64":
		return "darwin-arm64", nil
	case "darwin-amd64":
		return "darwin-x86_64", nil
	case "linux-amd64":
		return "linux-x86_64", nil
	case "linux-arm64":
		return "linux-aarch64", nil
	default:
		return "", fmt.Errorf("unsupported platform: %s/%s", runtime.GOOS, runtime.GOARCH)
	}
}

// Install extracts an .adpm archive and records it in the ledger.
func (o Options) Install(archive string) error { return o.installArchive(archive, "install") }
func (o Options) Upgrade(archive string) error { return o.installArchive(archive, "upgrade") }

func (o Options) installArchive(source, action string) error {
	if err := o.loadPolicy(); err != nil {
		return err
	}
	if o.policy.DenyLocal {
		return fmt.Errorf("security policy denies local archive installs")
	}
	db, prefix, err := o.paths()
	if err != nil {
		return err
	}
	stage, err := o.makeStage(db)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "package.adpm")
	if err := copyFile(source, archive, 0600); err != nil {
		return err
	}
	if o.Verify || o.VerifyRequired || o.policy.RequireSignatures {
		for _, suffix := range []string{sign.SigSuffix, ".asc", ".sha256"} {
			if err := copyFile(source+suffix, archive+suffix, 0600); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := o.verifyArchive(archive); err != nil {
			return err
		}
	}
	root := filepath.Join(stage, "tree")
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	if err := pkgarchive.ExtractAuto(archive, root); err != nil {
		return err
	}
	return o.installTree(db, prefix, root, archive, action, source)
}

// Rollback restores the snapshot taken by the last upgrade.
func (o Options) Rollback(name string) error {
	if err := o.loadPolicy(); err != nil {
		return err
	}
	if o.policy.Version != 0 {
		return fmt.Errorf("rollback snapshots cannot be revalidated under security policy; reinstall an approved archive")
	}

	db, prefix, err := o.paths()
	if err != nil {
		return err
	}
	unlock, err := lockInstall(db)
	if err != nil {
		return err
	}
	defer unlock()
	if err := o.prepareTarget(db, prefix); err != nil {
		return err
	}
	if err := checkPending(db); err != nil {
		return err
	}
	if _, err := state.EnsureIdentity(name, "package"); err != nil {
		return err
	}
	snapshot := filepath.Join(db, "rollback", name)
	recordPath := filepath.Join(snapshot, "record.json")
	data, err := os.ReadFile(recordPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no rollback snapshot for %q", name)
		}
		return err
	}
	var restored map[string]any
	if err := json.Unmarshal(data, &restored); err != nil {
		return fmt.Errorf("rollback record: %w", err)
	}
	if err := o.validateTargetRecord(prefix, restored); err != nil {
		return err
	}
	if err := checkSystemChange(db, name, restored); err != nil {
		return err
	}
	files, err := stringList(restored["files"])
	if err != nil {
		return err
	}
	if err := state.CheckOwnership(db, name, files); err != nil {
		return err
	}
	current, err := state.ReadInstalled(db, name)
	if err != nil {
		return err
	}
	manifestData, err := os.ReadFile(filepath.Join(snapshot, "manifest.json"))
	if err != nil {
		return err
	}
	var manifest []snapshotItem
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return fmt.Errorf("rollback manifest: %w", err)
	}
	if err := validateRollbackPermissions(prefix, snapshot, restored, manifest); err != nil {
		return err
	}
	for _, path := range files {
		keep, err := preserveModifiedConfig(current, path)
		if err != nil {
			return err
		}
		if keep {
			return fmt.Errorf("rollback would overwrite modified config %s; preserve or resolve it first", path)
		}
	}
	return o.transaction(db, prefix, name, fmt.Sprint(restored["version"]), files, current, func() error {
		fromVersion := ""
		if current != nil {
			if err := o.validateTargetRecord(prefix, current); err != nil {
				return err
			}
			fromVersion, _ = current["version"].(string)
			if err := removeOwnedFiles(db, name, current, o.checkpointAt); err != nil {
				return err
			}
		}
		for _, item := range manifest {
			if err := restoreItem(item); err != nil {
				return err
			}
			o.checkpointAt("rollback-file")
		}
		details := map[string]any{}
		if fromVersion != "" {
			details["from_version"] = fromVersion
		}
		if _, err := state.RecordInstall(db, restored, "rollback", details); err != nil {
			return err
		}
		fmt.Fprintf(o.out(), "rolled %s back\n", name)
		return nil
	})
}

// Uninstall deletes files still owned by the package and appends remove.
func (o Options) Uninstall(name string) error { return o.Remove([]string{name}) }

// List prints the current install ledger.
func (o Options) List() error {
	db, prefix, err := o.paths()
	if err != nil {
		return err
	}
	unlock, err := lockInstall(db)
	if err != nil {
		return err
	}
	defer unlock()
	if err := o.prepareTarget(db, prefix); err != nil {
		return err
	}
	records, err := state.ListInstalled(db)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		fmt.Fprintln(o.out(), "No packages installed via ADPM.")
		return nil
	}
	fmt.Fprintln(o.out(), "Installed ADPM packages:")
	for _, record := range records {
		fmt.Fprintf(o.out(), "  %s v%s   (%s)\n", record["name"], record["version"], record["prefix"])
	}
	return nil
}

func (o Options) installTree(db, prefix, root, archive, action string, sourceArchive ...string) error {
	unlock, err := lockInstall(db)
	if err != nil {
		return err
	}
	defer unlock()
	if err := o.prepareTarget(db, prefix); err != nil {
		return err
	}
	if err := checkPending(db); err != nil {
		return err
	}
	meta, err := readMeta(root)
	if err != nil {
		return err
	}
	name, version, err := packageIdentity(meta)
	if err != nil {
		return err
	}
	if err := checkSystemChange(db, name, meta); err != nil {
		return err
	}
	platform, err := o.compatiblePlatform(meta)
	if err != nil {
		return err
	}
	files, err := o.planFiles(root, prefix, platform)
	if err != nil {
		return err
	}
	if err := state.CheckOwnership(db, name, files); err != nil {
		return err
	}
	current, err := state.ReadInstalled(db, name)
	if err != nil {
		return err
	}
	if current == nil {
		action = "install"
	}
	if err := o.validateTargetRecord(prefix, current); err != nil {
		return err
	}
	if o.Root != "" {
		wheels, err := filepath.Glob(filepath.Join(root, "python", "*.whl"))
		if err != nil {
			return err
		}
		if len(wheels) > 0 {
			return fmt.Errorf("root installs require Python files staged in payload; wheel installation is not target-root safe")
		}
	}
	o.configs, err = o.prepareConfigs(root, prefix, platform, meta, current)
	if err != nil {
		return err
	}
	for _, side := range o.configs.Sidecars {
		for _, file := range files {
			if side == file {
				return fmt.Errorf("configuration proposal collides with payload: %s", side)
			}
		}
	}
	if err := state.CheckOwnership(db, name, o.configs.Sidecars); err != nil {
		return err
	}
	if err := o.checkSecurityTree(root); err != nil {
		return err
	}
	if err := o.validateHooks(root); err != nil {
		return err
	}
	extra := append([]string{}, o.configs.Sidecars...)
	if current != nil && action == "upgrade" {
		snapshotPaths, err := rollbackSnapshotPaths(db, name, current)
		if err != nil {
			return err
		}
		extra = append(extra, snapshotPaths...)
	}
	return o.transaction(db, prefix, name, version, files, current, func() error {
		if err := o.runHook(root, "PREINSTALL.sh", db, prefix, platform, name, version, action); err != nil {
			return err
		}
		if current != nil && action == "upgrade" {
			if err := snapshotInstall(db, name, current); err != nil {
				return err
			}
			if err := removeOwnedFiles(db, name, current, o.checkpointAt); err != nil {
				return err
			}
		}
		fmt.Fprintf(o.out(), "installing %s %s for %s into %s\n", name, version, platform, prefix)
		return o.applyAndRecord(db, prefix, root, archive, platform, meta, name, version, files, action, sourceArchive...)
	}, extra...)
}

func (o Options) applyAndRecord(db, prefix, root, archive, platform string, meta map[string]any, name, version string, files []string, action string, sourceArchive ...string) error {
	if !o.unpacked {
		if err := o.copyPlatformFiles(root, prefix, platform); err != nil {
			return err
		}
		if err := o.applyConfigs(); err != nil {
			return err
		}
	}
	if err := installWheels(root); err != nil {
		return err
	}
	if !o.configured {
		if err := o.runHook(root, "POSTINSTALL.sh", db, prefix, platform, name, version, action); err != nil {
			return err
		}
	}

	permissionBaseline, err := capturePermissions(prefix, files)
	if err != nil {
		return err
	}
	sum, err := fileSHA256(archive)
	if err != nil {
		return err
	}
	provenance, _ := meta["provenance"].(map[string]any)
	if provenance == nil {
		provenance = map[string]any{}
	}
	sourceFormat, _ := meta["source_format"].(string)
	if sourceFormat == "" {
		sourceFormat = "adpm"
	}
	if o.configs != nil {
		meta["config_baselines"] = o.configs.Baselines
	}
	origin := archive
	if len(sourceArchive) > 0 {
		origin = sourceArchive[0]
	}
	absArchive := origin
	if !strings.HasPrefix(origin, "https://") {
		if absolute, err := filepath.Abs(origin); err == nil {
			absArchive = absolute
		}
	}
	record := map[string]any{
		"name":               name,
		"version":            version,
		"prefix":             prefix,
		"installed_at":       installedAt(),
		"permissions":        permissionBaseline,
		"files":              files,
		"archive_path":       absArchive,
		"archive_sha256":     sum,
		"source_format":      sourceFormat,
		"provenance":         provenance,
		"advisory":           meta["advisory"],
		"sbom":               meta["sbom"],
		"elf_dependencies":   meta["elf_dependencies"],
		"arch_package":       meta["arch_package"],
		"dependencies":       meta["dependencies"],
		"config_files":       meta["config_files"],
		"config_baselines":   meta["config_baselines"],
		"replaces":           meta["replaces"],
		"provides":           meta["provides"],
		"conflicts":          meta["conflicts"],
		"build_dependencies": meta["build_dependencies"],
	}
	if _, err := state.RecordInstall(db, record, action, nil); err != nil {
		return err
	}
	return nil
}

func readMeta(root string) (map[string]any, error) {
	data, err := os.ReadFile(filepath.Join(root, "META.json"))
	if err != nil {
		return nil, fmt.Errorf("META.json missing from package")
	}
	var meta map[string]any
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("META.json: %w", err)
	}
	return meta, nil
}

func packageIdentity(meta map[string]any) (string, string, error) {
	name, _ := meta["name"].(string)
	version, _ := meta["version"].(string)
	name, err := state.EnsureIdentity(name, "package")
	if err != nil {
		return "", "", fmt.Errorf("invalid package name or version")
	}
	version, err = state.EnsureIdentity(version, "version")
	if err != nil {
		return "", "", fmt.Errorf("invalid package name or version")
	}
	return name, version, nil
}

func (o Options) compatiblePlatform(meta map[string]any) (string, error) {
	platform, err := Platform()
	if o.TargetPlatform != "" {
		platform, err = o.TargetPlatform, nil
	}
	if err != nil {
		return "", err
	}
	raw, _ := meta["platforms"].([]any)
	if len(raw) == 0 {
		return platform, nil
	}
	supported := make([]string, 0, len(raw))
	for _, item := range raw {
		text, _ := item.(string)
		if text == platform || text == "all" || text == "platform-agnostic" {
			return platform, nil
		}
		if text != "" {
			supported = append(supported, text)
		}
	}
	return "", fmt.Errorf("package supports %s, not %s", strings.Join(supported, ", "), platform)
}

func (o Options) planFiles(root, prefix, platform string) ([]string, error) {
	var files []string
	for _, kind := range []string{"bin", "lib"} {
		dir := filepath.Join(root, kind, platform)
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(path)
			if err != nil {
				return nil, err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if _, err := resolveInside(dir, path); err != nil {
					return nil, err
				}
			} else if !info.Mode().IsRegular() {
				continue
			}
			dest, err := safeJoin(prefix, filepath.Join(kind, entry.Name()))
			if err != nil {
				return nil, err
			}
			files = append(files, dest)
		}
	}
	payload := filepath.Join(root, "payload", platform)
	err := filepath.Walk(payload, func(path string, info os.FileInfo, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if path == payload || info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(payload, path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if _, err := resolveInside(payload, path); err != nil {
				return err
			}
		}
		mapped, err := o.mapPayload(rel)
		if err != nil {
			return err
		}
		dest, err := safeJoin(prefix, mapped)
		if err != nil {
			return err
		}
		files = append(files, dest)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return unique(files), nil
}

func (o Options) copyPlatformFiles(root, prefix, platform string) error {
	for _, kind := range []string{"bin", "lib"} {
		dir := filepath.Join(root, kind, platform)
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			src := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(src)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				src, err = resolveInside(dir, src)
				if err != nil {
					return err
				}
				info, err = os.Stat(src)
				if err != nil {
					return err
				}
			}
			if !info.Mode().IsRegular() {
				continue
			}
			dest, err := safeJoin(prefix, filepath.Join(kind, entry.Name()))
			if err != nil {
				return err
			}
			mode := info.Mode().Perm()
			if kind == "bin" {
				mode |= 0o111
			}
			if err := copyFile(src, dest, mode); err != nil {
				return err
			}
		}
	}
	payload := filepath.Join(root, "payload", platform)
	info, err := os.Stat(payload)
	if os.IsNotExist(err) || (err == nil && !info.IsDir()) {
		return nil
	}
	if err != nil {
		return err
	}
	return filepath.Walk(payload, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == payload || info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(payload, path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return o.installPayloadLink(payload, prefix, path)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		mapped, err := o.mapPayload(rel)
		if err != nil {
			return err
		}
		dest, err := safeJoin(prefix, mapped)
		if err != nil {
			return err
		}
		if o.configs != nil {
			if _, ok := o.configs.Changes[dest]; ok {
				return nil
			}
		}
		return copyFile(path, dest, info.Mode().Perm())
	})
}

func (o Options) installPayloadLink(payload, prefix, path string) error {
	resolved, err := resolveInside(payload, path)
	if err != nil {
		return err
	}
	targetRel, err := filepath.Rel(payload, resolved)
	if err != nil {
		return err
	}
	selfRel, err := filepath.Rel(payload, path)
	if err != nil {
		return err
	}
	mappedTarget, err := o.mapPayload(targetRel)
	if err != nil {
		return err
	}
	mappedSelf, err := o.mapPayload(selfRel)
	if err != nil {
		return err
	}
	dest, err := safeJoin(prefix, mappedSelf)
	if err != nil {
		return err
	}
	target, err := safeJoin(prefix, mappedTarget)
	if err != nil {
		return err
	}
	link, err := filepath.Rel(filepath.Dir(dest), target)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if _, statErr := os.Lstat(dest); statErr == nil {
		if err := os.Remove(dest); err != nil {
			return err
		}
	}
	return os.Symlink(link, dest)
}

func installWheels(root string) error {
	matches, err := filepath.Glob(filepath.Join(root, "python", "*.whl"))
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return nil
	}
	pip, err := exec.LookPath("pip3")
	if err != nil {
		if pip, err = exec.LookPath("pip"); err != nil {
			return fmt.Errorf("pip is required to install bundled wheels")
		}
	}
	args := []string{"install", "--user", "--no-index", "--find-links=" + filepath.Join(root, "python")}
	args = append(args, matches...)
	cmd := exec.Command(pip, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("wheel install failed: %w", err)
	}
	return nil
}

func (o Options) verifyArchive(archive string) error {
	if o.policy.RequireSignatures {
		_, err := sign.Verify(archive, "", sign.SystemTrustDirs(""), time.Now())
		return err
	}

	if err := verifyChecksum(archive, o.VerifyRequired); err != nil {
		return err
	}
	return o.verifySignature(archive)
}

func (o Options) trustDirs() ([]string, error) {
	if o.policy.Version != 0 {
		return sign.SystemTrustDirs(""), nil
	}

	if o.TrustDirs != nil {
		return o.TrustDirs, nil
	}
	configured := os.Getenv("ADPM_TRUSTED_KEY_DIR")
	if o.System {
		return sign.SystemTrustDirs(configured), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return sign.DefaultTrustDirs(home, configured), nil
}

func (o Options) verifySignature(archive string) error {
	edSig := archive + sign.SigSuffix
	gpgSig := archive + ".asc"
	edExists, err := regularFile(edSig)
	if err != nil {
		return err
	}
	gpgExists, err := regularFile(gpgSig)
	if err != nil {
		return err
	}
	if edExists {
		dirs, err := o.trustDirs()
		if err != nil {
			return err
		}
		result, err := sign.Verify(archive, edSig, dirs, time.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(o.errOut(), "signature ok (%s)\n", result.KeyID)
	}
	if gpgExists {
		if err := verifyGPG(archive); err != nil {
			return err
		}
	}
	if o.VerifyRequired && !edExists && !gpgExists {
		return fmt.Errorf("signature file missing (%s or %s) but verification is REQUIRED", edSig, gpgSig)
	}
	if !edExists && !gpgExists {
		fmt.Fprintf(o.errOut(), "signature file missing (%s or %s); skipping verification\n", edSig, gpgSig)
	}
	return nil
}

func regularFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", path)
	}
	return true, nil
}

func verifyChecksum(archive string, required bool) error {
	sidecar := archive + ".sha256"
	data, err := os.ReadFile(sidecar)
	if os.IsNotExist(err) {
		if required {
			return fmt.Errorf("checksum file missing (%s)", sidecar)
		}
		return nil
	}
	if err != nil {
		return err
	}
	field := ""
	if line := strings.TrimSpace(strings.Split(string(data), "\n")[0]); line != "" {
		field = strings.Fields(line)[0]
	}
	actual, err := fileSHA256(archive)
	if err != nil {
		return err
	}
	if !checksumsEqual(field, actual) {
		return fmt.Errorf("SHA-256 checksum verification FAILED")
	}
	return nil
}

func checksumsEqual(expectedHex, actualHex string) bool {
	expected, err := hex.DecodeString(expectedHex)
	if err != nil {
		return false
	}
	actual, err := hex.DecodeString(actualHex)
	if err != nil || len(expected) != len(actual) || len(actual) != sha256.Size {
		return false
	}
	return subtle.ConstantTimeCompare(expected, actual) == 1
}

func verifyGPG(archive string) error {
	sig := archive + ".asc"
	args := []string{"--verify", sig, archive}
	if keyring := os.Getenv("ADPM_TRUSTED_KEYS"); keyring != "" {
		info, err := os.Stat(keyring)
		if err == nil && !info.IsDir() {
			args = []string{"--no-default-keyring", "--keyring", keyring, "--verify", sig, archive}
		}
	}
	cmd := exec.Command("gpg", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 400 {
			msg = msg[:400]
		}
		if msg == "" {
			return fmt.Errorf("signature verification FAILED")
		}
		return fmt.Errorf("signature verification FAILED: %s", msg)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func removeOwnedFiles(db, name string, record map[string]any, checkpoint ...func(string)) error {
	files, err := stringList(record["files"])
	if err != nil {
		return err
	}
	ownersDoc, err := state.ReadOwners(db)
	if err != nil {
		return err
	}
	owners, _ := ownersDoc["files"].(map[string]any)
	for _, path := range files {
		owner, _ := owners[path].(map[string]any)
		if owner != nil && owner["package"] != name {
			continue
		}
		keep, err := preserveModifiedConfig(record, path)
		if err != nil {
			return err
		}
		if keep {
			continue
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		if len(checkpoint) > 0 {
			checkpoint[0]("remove-file")
		}

	}
	return nil
}

type snapshotItem struct {
	Target string  `json:"target"`
	Backup string  `json:"backup,omitempty"`
	Link   string  `json:"link,omitempty"`
	Mode   *uint32 `json:"mode,omitempty"`
	UID    *uint32 `json:"uid,omitempty"`
	GID    *uint32 `json:"gid,omitempty"`
}

func snapshotInstall(db, name string, record map[string]any) error {
	var err error
	record, err = configSnapshotRecord(record)
	if err != nil {
		return err
	}

	snapshot := filepath.Join(db, "rollback", name)
	if err := os.RemoveAll(snapshot); err != nil {
		return err
	}
	filesDir := filepath.Join(snapshot, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return err
	}
	files, err := stringList(record["files"])
	if err != nil {
		return err
	}
	var manifest []snapshotItem
	for index, target := range files {
		info, err := os.Lstat(target)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		item := snapshotItem{Target: target}
		mode := uint32(info.Mode())
		uid, gid, _, err := permissions.IDs(info)
		if err != nil {
			return err
		}
		item.Mode, item.UID, item.GID = &mode, &uid, &gid
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(target)
			if err != nil {
				return err
			}
			item.Link = link
		} else if info.Mode().IsRegular() {
			backup := filepath.Join(filesDir, strconv.Itoa(index))
			if err := copyFile(target, backup, 0600); err != nil {
				return err
			}
			item.Backup = backup
		} else {
			continue
		}
		manifest = append(manifest, item)
	}
	if manifest == nil {
		manifest = []snapshotItem{}
	}
	if err := writeJSON(filepath.Join(snapshot, "record.json"), record); err != nil {
		return err
	}
	return writeJSON(filepath.Join(snapshot, "manifest.json"), manifest)
}

func restoreItem(item snapshotItem) error {
	if err := os.MkdirAll(filepath.Dir(item.Target), 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(item.Target); err == nil {
		if err := os.Remove(item.Target); err != nil {
			return err
		}
	}
	if item.Link != "" {
		if err := os.Symlink(item.Link, item.Target); err != nil {
			return err
		}
		if item.UID != nil && item.GID != nil {
			return os.Lchown(item.Target, int(*item.UID), int(*item.GID))
		}
		return nil
	}
	if item.Backup == "" {
		return nil
	}
	info, err := os.Stat(item.Backup)
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	if item.Mode != nil {
		mode = os.FileMode(*item.Mode) & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	}
	if err := copyFile(item.Backup, item.Target, mode); err != nil {
		return err
	}
	if item.UID != nil && item.GID != nil {
		if err := os.Chown(item.Target, int(*item.UID), int(*item.GID)); err != nil {
			return err
		}
		return os.Chmod(item.Target, mode)
	}
	return nil
}

func writeJSON(path string, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(encoded, '\n'), 0o644)
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".adpm-copy-*")
	if err != nil {
		return err
	}
	temp := out.Name()
	defer os.Remove(temp)
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(temp, dst)
}

func mapPayload(rel string) (string, error) {
	rel = filepath.Clean(rel)
	if filepath.IsAbs(rel) || escapes(rel) {
		return "", fmt.Errorf("payload path escapes package: %s", rel)
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	if len(parts) >= 2 && parts[0] == "usr" && parts[1] == "local" {
		parts = parts[2:]
	} else if len(parts) >= 1 && parts[0] == "usr" {
		parts = parts[1:]
	}
	if len(parts) == 0 || (len(parts) == 1 && parts[0] == ".") {
		return "", fmt.Errorf("payload path maps to the prefix root: %s", rel)
	}
	mapped := filepath.Join(parts...)
	if filepath.IsAbs(mapped) || escapes(mapped) {
		return "", fmt.Errorf("payload path escapes prefix: %s", rel)
	}
	return mapped, nil
}

func resolveInside(root, path string) (string, error) {
	current := path
	for hop := 0; hop < 8; hop++ {
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if _, err := inside(root, current); err != nil {
				return "", fmt.Errorf("symlink escapes payload: %s", path)
			}
			return current, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if _, err := inside(root, current); err != nil {
				return "", fmt.Errorf("symlink escapes payload: %s", path)
			}
			return current, nil
		}
		target, err := os.Readlink(current)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(target) {
			return "", fmt.Errorf("symlink escapes payload: %s", path)
		}
		next := filepath.Clean(filepath.Join(filepath.Dir(current), target))
		if _, err := inside(root, next); err != nil {
			return "", fmt.Errorf("symlink escapes payload: %s", path)
		}
		current = next
	}
	return "", fmt.Errorf("symlink chain too deep: %s", path)
}

func safeJoin(root, rel string) (string, error) {
	rel = filepath.Clean(rel)
	if filepath.IsAbs(rel) || escapes(rel) {
		return "", fmt.Errorf("unsafe install path %q", rel)
	}
	if _, err := os.Stat(root); err == nil {
		if err := permissions.TrustedDir(root); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	current := root
	parts := strings.Split(rel, string(os.PathSeparator))
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		if i == len(parts)-1 {
			break
		}
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to traverse symlink %s", current)
		}
		if err := permissions.TrustedDir(current); err != nil {
			return "", err
		}
	}
	if _, err := inside(root, current); err != nil {
		return "", err
	}
	return current, nil
}

func inside(root, target string) (string, error) {
	rel, err := filepath.Rel(root, target)
	if err != nil || escapes(rel) {
		return "", fmt.Errorf("path escapes destination: %s", target)
	}
	return rel, nil
}

func escapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func unique(files []string) []string {
	if len(files) == 0 {
		return []string{}
	}
	out := []string{files[0]}
	for _, file := range files[1:] {
		if file != out[len(out)-1] {
			out = append(out, file)
		}
	}
	return out
}

func stringList(value any) ([]string, error) {
	switch typed := value.(type) {
	case nil:
		return []string{}, nil
	case []string:
		return append([]string(nil), typed...), nil
	case []any:
		files := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("file list contains a non-string")
			}
			files = append(files, text)
		}
		return files, nil
	default:
		return nil, fmt.Errorf("file list has unexpected type %T", value)
	}
}

func installedAt() string {
	return time.Now().UTC().Truncate(time.Second).Format("2006-01-02T15:04:05Z")
}

func (o Options) checkpointAt(phase string) {
	if o.checkpoint != nil {
		o.checkpoint(phase)
	}
}
