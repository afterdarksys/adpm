package systembuild

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/afterdarksys/adpm/internal/templates"
)

func definition() templates.Resolved {
	return templates.Resolved{Schema: 1, Kind: "system", Inputs: map[string]string{}, Document: map[string]any{"name": "test", "platform": "linux-x86_64", "files": []any{map[string]any{"path": "etc/hostname", "content": "test\n"}}}}
}
func TestPlanBuildAndLock(t *testing.T) {
	dir := t.TempDir()
	r := definition()
	lock, err := Run(context.Background(), r, Options{PlanOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(lock)
	lockPath := filepath.Join(dir, "lock.json")
	os.WriteFile(lockPath, data, 0600)
	output := filepath.Join(dir, "root")
	if _, err = Run(context.Background(), r, Options{Output: output, Locked: lockPath}); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(output, "etc/hostname"))
	if err != nil || string(content) != "test\n" {
		t.Fatalf("%q %v", content, err)
	}
	if _, err = os.Stat(filepath.Join(output, "var/lib/adpm/system-lock.json")); err != nil {
		t.Fatal(err)
	}
	if _, err = Run(context.Background(), r, Options{Output: output}); err == nil {
		t.Fatal("accepted existing output")
	}
	r.Document["name"] = "changed"
	if _, err = Run(context.Background(), r, Options{Output: filepath.Join(dir, "changed"), Locked: lockPath}); err == nil {
		t.Fatal("accepted changed input")
	}
}
func TestOverlayDriftAndFailure(t *testing.T) {
	dir := t.TempDir()
	overlay := filepath.Join(dir, "overlay")
	os.Mkdir(overlay, 0755)
	file := filepath.Join(overlay, "hello")
	os.WriteFile(file, []byte("one"), 0644)
	r := definition()
	r.Document["overlays"] = []any{overlay}
	lock, err := Run(context.Background(), r, Options{PlanOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(lock)
	path := filepath.Join(dir, "lock.json")
	os.WriteFile(path, data, 0600)
	os.WriteFile(file, []byte("two"), 0644)
	output := filepath.Join(dir, "root")
	if _, err = Run(context.Background(), r, Options{Output: output, Locked: path}); err == nil {
		t.Fatal("accepted overlay drift")
	}
	if _, err = os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("published failed root")
	}
	os.Symlink("/tmp", filepath.Join(overlay, "escape"))
	if _, err = Run(context.Background(), r, Options{PlanOnly: true}); err == nil {
		t.Fatal("accepted symlink")
	}
}
func TestUnsafeFiles(t *testing.T) {
	for _, path := range []string{"../escape", "/etc/escape", "var/lib/adpm/installed/evil.json", "a/../escape"} {
		r := definition()
		r.Document["files"] = []any{map[string]any{"path": path, "content": "bad"}}
		if _, err := Run(context.Background(), r, Options{PlanOnly: true}); err == nil {
			t.Fatalf("accepted %s", path)
		}
	}
}
func TestCollision(t *testing.T) {
	r := definition()
	files := r.Document["files"].([]any)
	r.Document["files"] = append(files, files[0])
	if _, err := Run(context.Background(), r, Options{PlanOnly: true}); err == nil {
		t.Fatal("accepted collision")
	}
}

func TestCanceledBuildDoesNotPublish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	output := filepath.Join(t.TempDir(), "root")
	if _, err := Run(ctx, definition(), Options{Output: output}); err == nil {
		t.Fatal("ignored cancellation")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("published canceled build")
	}
}

func TestOverlayCannotTraverseExistingSymlinkParent(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside")
	os.MkdirAll(filepath.Join(outside, "existing"), 0755)
	target := filepath.Join(dir, "target")
	os.Mkdir(target, 0755)
	os.Symlink(outside, filepath.Join(target, "link"))
	if err = writeNew(filepath.Join(target, "link/existing/escaped"), []byte("bad"), 0644); err == nil {
		t.Fatal("followed symlink parent")
	}
	if _, err = os.Stat(filepath.Join(outside, "existing/escaped")); !os.IsNotExist(err) {
		t.Fatal("wrote outside root")
	}
}
