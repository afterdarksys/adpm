package build

import (
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// Minimal ELF64 fixture with dynamic metadata; no compiler or executable code.
func elfFixture(machine elf.Machine, soname, needed, interpreter string) []byte {
	data := make([]byte, 704)
	copy(data, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	put16 := func(at int, v uint16) { binary.LittleEndian.PutUint16(data[at:], v) }
	put32 := func(at int, v uint32) { binary.LittleEndian.PutUint32(data[at:], v) }
	put64 := func(at int, v uint64) { binary.LittleEndian.PutUint64(data[at:], v) }
	put16(16, 3)
	put16(18, uint16(machine))
	put32(20, 1)
	put64(32, 64)
	put64(40, 512)
	put16(52, 64)
	put16(54, 56)
	put16(58, 64)
	put16(60, 3)
	if interpreter != "" {
		put16(56, 1)
		put32(64, 3)
		put64(72, 128)
		put64(96, uint64(len(interpreter)+1))
		copy(data[128:], interpreter)
	}
	str := "\x00"
	count := 0
	add := func(tag elf.DynTag, value string) {
		if value == "" {
			return
		}
		put64(384+count*16, uint64(tag))
		put64(392+count*16, uint64(len(str)))
		str += value + "\x00"
		count++
	}
	add(elf.DT_SONAME, soname)
	add(elf.DT_NEEDED, needed)
	copy(data[256:], str)
	put32(580, 3)
	put64(600, 256)
	put64(608, uint64(len(str)))
	put32(644, 6)
	put64(664, 384)
	put64(672, uint64((count+1)*16))
	put32(680, 1)
	put64(696, 16)
	return data
}
func TestELFDependencyMetadata(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "lib"), 0755)
	path := filepath.Join(root, "lib", "libdemo.so.1")
	os.WriteFile(path, elfFixture(elf.EM_X86_64, "libdemo.so.1", "libc.so.6", "/lib/ld-linux-x86-64.so.2"), 0644)
	report, err := InspectELF(root, "linux-x86_64")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Requires) != 2 || report.Provides[elfCapability("linux-x86_64", "soname", "libdemo.so.1")] != "libdemo.so.1" {
		t.Fatalf("%+v", report)
	}
	meta := map[string]any{}
	if err := addELFMetadata(meta, report); err != nil {
		t.Fatal(err)
	}
	if len(meta["dependencies"].(map[string]any)) != 2 {
		t.Fatal(meta)
	}
	if _, err := InspectELF(root, "linux-aarch64"); err == nil {
		t.Fatal("accepted wrong ELF machine")
	}
	os.WriteFile(path, []byte("\x7fELFbroken"), 0644)
	if _, err := InspectELF(root, "linux-x86_64"); err == nil {
		t.Fatal("accepted malformed ELF")
	}
}
func TestELFSelfProvidedDependency(t *testing.T) {
	cap := elfCapability("linux-x86_64", "soname", "libself.so.1")
	meta := map[string]any{}
	if err := addELFMetadata(meta, ELFReport{Requires: map[string]string{cap: "libself.so.1"}, Provides: map[string]string{cap: "libself.so.1"}}); err != nil {
		t.Fatal(err)
	}
	if len(meta["dependencies"].(map[string]any)) != 0 {
		t.Fatal("self dependency emitted")
	}
	if cap == elfCapability("linux-aarch64", "soname", "libself.so.1") {
		t.Fatal("architecture not qualified")
	}
}
