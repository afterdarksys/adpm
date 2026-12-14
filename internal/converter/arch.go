package converter

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/afterdarksys/adpm/internal/archpkg"
	"github.com/afterdarksys/adpm/internal/pkgarchive"
)

func archExtension(format string) string {
	if format == "arch.xz" {
		return ".pkg.tar.xz"
	}
	return ".pkg.tar.zst"
}

func readArchControl(stage, name string, required bool) ([]byte, error) {
	path := filepath.Join(stage, name)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) && !required {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, fmt.Errorf("%s must be a regular file no larger than 16 MiB", name)
	}
	data, err := os.ReadFile(path)
	if err == nil && !utf8.Valid(data) {
		return nil, fmt.Errorf("%s must contain UTF-8 text", name)
	}
	return data, err
}

func extractArch(input, stage string, meta *metadata) error {
	if err := pkgarchive.ExtractAuto(input, stage); err != nil {
		return err
	}
	// These are ADPM control paths, never valid metadata for an Arch input.
	for _, reserved := range []string{"META.json", "INSTALL.sh", "PREINSTALL.sh", "POSTINSTALL.sh", "payload"} {
		if _, err := os.Lstat(filepath.Join(stage, reserved)); err == nil {
			return fmt.Errorf("Arch payload collides with ADPM control path %s", reserved)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	data, err := readArchControl(stage, ".PKGINFO", true)
	if err != nil {
		return err
	}
	m, err := archpkg.Parse(data)
	if err != nil {
		return err
	}
	if meta.Name == "" {
		meta.Name = m.One("pkgname")
	}
	if meta.Version == "" {
		meta.Version = m.One("pkgver")
	}
	meta.Description = m.One("pkgdesc")
	for _, item := range []struct {
		name   string
		target *string
	}{{".INSTALL", &m.InstallScript}, {".BUILDINFO", &m.BuildInfo}} {
		data, err := readArchControl(stage, item.name, false)
		if err != nil {
			return err
		}
		*item.target = string(data)
	}
	for _, p := range m.Fields["backup"] {
		info, err := os.Lstat(filepath.Join(stage, filepath.FromSlash(p)))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("Arch backup %s must reference a packaged regular file", p)
		}
	}
	meta.Arch = m
	for _, name := range []string{".PKGINFO", ".BUILDINFO", ".MTREE", ".INSTALL"} {
		if err := os.Remove(filepath.Join(stage, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if len(m.Fields["depend"]) > 0 || len(m.Fields["backup"]) > 0 || m.InstallScript != "" {
		fmt.Fprintln(os.Stderr, "Arch dependencies, backup paths and install scripts are preserved in arch_package metadata; ADPM does not enforce or execute these native declarations. Review them before migration.")
	}
	return nil
}

func emitArch(stage, output, format string, meta metadata, platform string) error {
	if !strings.HasPrefix(platform, "linux-") {
		return fmt.Errorf("Arch output requires a Linux target; use --arch linux-x86_64 (or the appropriate architecture)")
	}
	for _, name := range []string{".PKGINFO", ".BUILDINFO", ".MTREE", ".INSTALL"} {
		path := filepath.Join(stage, name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("Arch control path %s must be a regular file", name)
		}
		if name == ".INSTALL" && meta.Arch == nil {
			return fmt.Errorf("unrecognized native .INSTALL script; use --inpkg arch for Arch input")
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	fields := map[string][]string{}
	if meta.Arch != nil {
		for k, v := range meta.Arch.Fields {
			fields[k] = append([]string(nil), v...)
		}
	}
	version := meta.Version
	if !archpkg.VersionPattern.MatchString(version) {
		version += "-1"
	}
	arch := meta.OutputArch
	if arch == "" {
		arch = strings.TrimPrefix(platform, "linux-")
	}
	set := func(k, v string) { fields[k] = []string{v} }
	set("pkgname", meta.Name)
	set("pkgbase", meta.Name)
	set("pkgver", version)
	set("arch", arch)
	set("pkgdesc", meta.Description)
	set("packager", meta.Packager)
	set("builddate", strconv.FormatInt(time.Now().Unix(), 10))
	if len(fields["xdata"]) == 0 {
		set("xdata", "pkgtype=pkg")
	}
	// Ordinary ADPM dependency constraints are translated only when Arch can
	// represent them exactly. Native Arch dependencies are retained verbatim.
	if meta.Arch == nil {
		for name, value := range meta.Dependencies {
			constraint := ""
			switch v := value.(type) {
			case string:
				constraint = v
			case map[string]interface{}:
				typ, _ := v["type"].(string)
				if typ != "" && typ != "adpm" {
					return fmt.Errorf("cannot translate %s dependency %s to Arch", typ, name)
				}
				constraint, _ = v["version"].(string)
			default:
				return fmt.Errorf("invalid dependency %s", name)
			}
			if !archpkg.NamePattern.MatchString(name) {
				return fmt.Errorf("invalid Arch dependency name %s", name)
			}
			if constraint == "*" || constraint == "latest" {
				constraint = ""
			}
			if strings.HasPrefix(constraint, "==") {
				constraint = strings.TrimPrefix(constraint, "=")
			}
			if strings.ContainsAny(constraint, " ,|!\t\n") {
				return fmt.Errorf("cannot translate compound dependency constraint for %s", name)
			}
			if constraint != "" && !strings.ContainsAny(constraint[:1], "<>=") {
				constraint = "=" + constraint
			}
			fields["depend"] = append(fields["depend"], name+constraint)
		}
		sort.Strings(fields["depend"])
	}
	var size int64
	if err := filepath.Walk(stage, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			size += info.Size()
		}
		return nil
	}); err != nil {
		return err
	}
	set("size", strconv.FormatInt(size, 10))
	recipe := archRecipe(fields)
	if meta.Arch != nil && meta.Arch.InstallScript != "" {
		recipe += "# Supply the retained native .INSTALL as retained.install.\ninstall=retained.install\n"
	}
	// Keep the actual synthesized PKGBUILD available alongside its BUILDINFO
	// hash. It describes repackaging a staged payload, not compiling sources.
	xdata := []string{}
	for _, value := range fields["xdata"] {
		if !strings.HasPrefix(value, "adpm-conversion-recipe=") {
			xdata = append(xdata, value)
		}
	}
	fields["xdata"] = append(xdata, "adpm-conversion-recipe="+base64.StdEncoding.EncodeToString([]byte(recipe)))
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var pkginfo strings.Builder
	for _, k := range keys {
		for _, v := range fields[k] {
			if strings.ContainsAny(k+v, "\r\n\x00") {
				return fmt.Errorf("invalid Arch metadata value for %s", k)
			}
			fmt.Fprintf(&pkginfo, "%s = %s\n", k, v)
		}
	}
	if _, err := archpkg.Parse([]byte(pkginfo.String())); err != nil {
		return err
	}
	for _, p := range fields["backup"] {
		info, err := os.Lstat(filepath.Join(stage, p))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("backup path %s missing from output payload", p)
		}
	}
	if err := os.WriteFile(filepath.Join(stage, ".PKGINFO"), []byte(pkginfo.String()), 0644); err != nil {
		return err
	}
	if meta.Arch != nil && meta.Arch.InstallScript != "" {
		if err := os.WriteFile(filepath.Join(stage, ".INSTALL"), []byte(meta.Arch.InstallScript), 0644); err != nil {
			return err
		}
	}
	// Conversion is a new build. Never reuse an input manifest for changed bytes.
	digest := sha256.Sum256([]byte(recipe))
	buildinfo := fmt.Sprintf("format = 2\npkgname = %s\npkgbase = %s\npkgver = %s\npkgarch = %s\npkgbuild_sha256 = %x\npackager = %s\nbuilddate = %s\nbuilddir = /build/adpm-convert\nbuildtool = adpm\nbuildtoolver = 0.3.0-1\n", meta.Name, meta.Name, version, arch, digest, meta.Packager, fields["builddate"][0])
	if err := os.WriteFile(filepath.Join(stage, ".BUILDINFO"), []byte(buildinfo), 0644); err != nil {
		return err
	}
	cmd := exec.Command("bsdtar", "--format=mtree", "--options=!all,type,uid,gid,mode,size,sha256,link", "-cf", "-", ".")
	cmd.Dir = stage
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	manifest, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("bsdtar is required to generate Arch .MTREE: %w: %s", err, &stderr)
	}
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(manifest); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, ".MTREE"), compressed.Bytes(), 0644); err != nil {
		return err
	}
	compression := "zstd"
	if format == "arch.xz" {
		compression = "xz"
	}
	return pkgarchive.WriteTarCompressed(stage, output, compression)
}

func archRecipe(fields map[string][]string) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	version := fields["pkgver"][0]
	epoch := ""
	if prefix, rest, ok := strings.Cut(version, ":"); ok {
		epoch, version = prefix, rest
	}
	sep := strings.LastIndex(version, "-")
	var b strings.Builder
	b.WriteString("# Generated ADPM conversion recipe; uses a pre-staged srcdir/payload.\n")
	fmt.Fprintf(&b, "pkgname=%s\npkgver=%s\npkgrel=%s\n", quote(fields["pkgname"][0]), quote(version[:sep]), quote(version[sep+1:]))
	if epoch != "" {
		fmt.Fprintf(&b, "epoch=%s\n", quote(epoch))
	}
	for _, pair := range [][2]string{{"arch", "arch"}, {"license", "license"}, {"depend", "depends"}, {"optdepend", "optdepends"}, {"backup", "backup"}, {"provides", "provides"}, {"conflict", "conflicts"}, {"replaces", "replaces"}, {"group", "groups"}} {
		if len(fields[pair[0]]) == 0 {
			continue
		}
		fmt.Fprintf(&b, "%s=(", pair[1])
		for _, v := range fields[pair[0]] {
			fmt.Fprintf(&b, "%s ", quote(v))
		}
		b.WriteString(")\n")
	}
	b.WriteString("package() {\n  cp -a \"$srcdir/payload/.\" \"$pkgdir/\"\n}\n")
	return b.String()
}
