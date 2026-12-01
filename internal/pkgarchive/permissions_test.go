package pkgarchive

import (
	"archive/tar"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRejectUnsafeRawPermissions(t *testing.T) {
	for _, mode := range []uint64{0100666, 0100777, 0104755, 0102755, 0040777, 0041777} {
		t.Run(fmt.Sprintf("%o", mode), func(t *testing.T) {
			var b bytes.Buffer
			tw := tar.NewWriter(&b)
			kind := byte(tar.TypeReg)
			if mode&0170000 == 0040000 {
				kind = tar.TypeDir
			}
			if err := tw.WriteHeader(&tar.Header{Name: "bad", Mode: int64(mode & 07777), Typeflag: kind}); err != nil {
				t.Fatal(err)
			}
			tw.Close()
			if err := extractTar(bytes.NewReader(b.Bytes()), t.TempDir()); err == nil {
				t.Fatal("tar accepted unsafe mode")
			}
			name := "bad\x00"
			header := fmt.Sprintf("070701%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x", 1, mode, 0, 0, 1, 0, 0, 0, 0, 0, 0, len(name), 0)
			data := []byte(header + name)
			data = append(data, make([]byte, (4-len(data)%4)%4)...)
			if err := extractCPIO(bytes.NewReader(data), t.TempDir()); err == nil {
				t.Fatal("cpio accepted unsafe mode")
			}
			// An error must happen at the mode check, not merely at the missing trailer.
			out := t.TempDir()
			_ = extractCPIO(bytes.NewReader(data), out)
			if _, err := os.Lstat(filepath.Join(out, "bad")); !os.IsNotExist(err) {
				t.Fatal("unsafe entry extracted")
			}
			odc := fmt.Sprintf("070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o", 0, 1, mode, 0, 0, 1, 0, 0, len(name), 0)
			out = t.TempDir()
			_ = extractODC(bytes.NewReader([]byte(odc+name)), out)
			if _, err := os.Lstat(filepath.Join(out, "bad")); !os.IsNotExist(err) {
				t.Fatal("unsafe odc entry extracted")
			}
		})
	}
}

func TestWritersRejectUnsafeSourcePermissions(t *testing.T) {
	root := fixture(t)
	path := filepath.Join(root, "bin", "hello")
	if err := os.Chmod(path, 0777); err != nil {
		t.Fatal(err)
	}
	if err := WriteCPIO(root, filepath.Join(t.TempDir(), "bad.cpio"), "none"); err == nil {
		t.Fatal("cpio writer accepted unsafe source")
	}
	if err := WriteTarGz(root, filepath.Join(t.TempDir(), "bad.tgz")); err == nil {
		t.Fatal("tar writer accepted unsafe source")
	}
}

func TestRejectArchiveACL(t *testing.T) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: "bad", Mode: 0644, Typeflag: tar.TypeReg, PAXRecords: map[string]string{"SCHILY.acl.access": "user::rw-,other::rwx"}}); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	if err := extractTar(bytes.NewReader(b.Bytes()), t.TempDir()); err == nil {
		t.Fatal("accepted ACL")
	}
}
