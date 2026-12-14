package pkgarchive

import (
	"archive/tar"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTarHardLinksStayInsideExtractedPayload(t *testing.T) {
	for _, target := range []string{"file", "../outside", "absent"} {
		t.Run(target, func(t *testing.T) {
			archive := filepath.Join(t.TempDir(), "links.tar")
			f, err := os.Create(archive)
			if err != nil {
				t.Fatal(err)
			}
			tw := tar.NewWriter(f)
			if err := tw.WriteHeader(&tar.Header{Name: "file", Mode: 0644, Size: 4}); err != nil {
				t.Fatal(err)
			}
			tw.Write([]byte("data"))
			if err := tw.WriteHeader(&tar.Header{Name: "link", Mode: 0644, Typeflag: tar.TypeLink, Linkname: target}); err != nil {
				t.Fatal(err)
			}
			tw.Close()
			f.Close()
			dest := t.TempDir()
			err = ExtractAuto(archive, dest)
			if target != "file" {
				if err == nil {
					t.Fatal("accepted unsafe hardlink")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dest, "link"))
			if err != nil || string(data) != "data" {
				t.Fatal("lost hardlink content", err)
			}
		})
	}
}

func TestXZChecksumFailureIsNotIgnored(t *testing.T) {
	if _, err := exec.LookPath("xz"); err != nil {
		t.Skip("xz unavailable")
	}
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "file"), []byte("data"), 0644)
	archive := filepath.Join(t.TempDir(), "data.tar.xz")
	if err := WriteTarCompressed(root, archive, "xz"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(archive, data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := ExtractAuto(archive, t.TempDir()); err == nil {
		t.Fatal("ignored corrupt xz footer")
	}
}
