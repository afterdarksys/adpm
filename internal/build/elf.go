package build

import (
	"crypto/sha256"
	"debug/elf"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ELFReport describes static metadata inspection; it never executes a binary.
type ELFReport struct {
	Requires map[string]string `json:"requires"`
	Provides map[string]string `json:"provides"`
}

func elfCapability(platform, kind, value string) string {
	return fmt.Sprintf("elf:%s:%s:%x", platform, kind, sha256.Sum256([]byte(value)))
}

func InspectELF(payload, platform string) (ELFReport, error) {
	report := ELFReport{Requires: map[string]string{}, Provides: map[string]string{}}
	if platform != "linux-x86_64" && platform != "linux-aarch64" {
		return report, fmt.Errorf("ELF dependency generation requires a supported Linux platform")
	}
	err := filepath.Walk(payload, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(path)
			if os.IsNotExist(err) {
				return nil
			}
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(payload, target)
			if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
				return fmt.Errorf("ELF alias escapes payload")
			}
			info, err = os.Stat(path)
			if err != nil {
				return err
			}
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		var magic [4]byte
		_, readErr := io.ReadFull(f, magic[:])
		f.Close()
		if readErr != nil || string(magic[:]) != "\x7fELF" {
			return nil
		}
		obj, err := elf.Open(path)
		if err != nil {
			return fmt.Errorf("ELF %s: %w", path, err)
		}
		defer obj.Close()
		if obj.Type != elf.ET_EXEC && obj.Type != elf.ET_DYN {
			return nil
		}
		expected := elf.EM_X86_64
		if platform == "linux-aarch64" {
			expected = elf.EM_AARCH64
		}
		if obj.Machine != expected || obj.Class != elf.ELFCLASS64 || obj.Data != elf.ELFDATA2LSB {
			return fmt.Errorf("ELF architecture differs from %s: %s", platform, path)
		}
		needed, err := obj.ImportedLibraries()
		if err != nil {
			return err
		}
		for _, name := range needed {
			report.Requires[elfCapability(platform, "soname", name)] = name
		}
		sonames, err := obj.DynString(elf.DT_SONAME)
		if err != nil {
			return err
		}
		for _, name := range sonames {
			report.Provides[elfCapability(platform, "soname", name)] = name
		}
		rel, err := filepath.Rel(payload, path)
		if err != nil {
			return err
		}
		if obj.Type == elf.ET_DYN {
			installed := "/" + filepath.ToSlash(rel)
			report.Provides[elfCapability(platform, "interpreter", installed)] = installed
		}
		for _, prog := range obj.Progs {
			if prog.Type == elf.PT_INTERP {
				data, err := io.ReadAll(io.LimitReader(prog.Open(), 4097))
				if err != nil {
					return err
				}
				if len(data) == 0 || len(data) > 4096 || data[len(data)-1] != 0 {
					return fmt.Errorf("invalid ELF interpreter")
				}
				name := strings.TrimSuffix(string(data), "\x00")
				if !strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) || filepath.Clean(name) != name {
					return fmt.Errorf("invalid ELF interpreter %q", name)
				}
				report.Requires[elfCapability(platform, "interpreter", name)] = name
			}
		}
		return nil
	})
	return report, err
}
func addELFMetadata(meta map[string]any, report ELFReport) error {
	dependencies, _ := meta["dependencies"].(map[string]any)
	if dependencies == nil {
		dependencies = map[string]any{}
	}
	provides, _ := meta["provides"].(map[string]any)
	if provides == nil {
		provides = map[string]any{}
	}
	var names []string
	for name := range report.Provides {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if old, ok := provides[name]; ok && old != "1" {
			return fmt.Errorf("explicit ELF provider conflicts with generated metadata")
		}
		provides[name] = "1"
	}
	for name := range report.Requires {
		if _, ok := report.Provides[name]; !ok {
			if _, ok := dependencies[name]; ok {
				return fmt.Errorf("explicit ELF dependency conflicts with generated metadata")
			}
			dependencies[name] = "=1"
		}
	}
	meta["dependencies"], meta["provides"], meta["elf_dependencies"] = dependencies, provides, report
	return nil
}
