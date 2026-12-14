package build

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afterdarksys/adpm/internal/pkgarchive"
	"github.com/afterdarksys/adpm/internal/state"
)

func writeRecipe(t *testing.T, root, steps string) string {
	t.Helper()
	source := filepath.Join(root, "src")
	if err := os.MkdirAll(source, 0755); err != nil {
		t.Fatal(err)
	}
	recipe := filepath.Join(root, "package.yaml")
	text := "schema: 1\nname: hello\nversion: '1.0'\nsource:\n  path: src\n" + steps
	if err := os.WriteFile(recipe, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return recipe
}

func recipeSettings(t *testing.T, root string) RecipeOptions {
	t.Helper()
	return RecipeOptions{Package: Options{Output: filepath.Join(root, "dist"), Compress: "gzip", DB: filepath.Join(root, "db"), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, WorkDir: filepath.Join(root, "work"), Timeout: 10 * time.Second, Jobs: 1}
}

func TestRecipeCompilesChecksStagesAndRecords(t *testing.T) {
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("C compiler unavailable")
	}
	root := t.TempDir()
	recipe := writeRecipe(t, root, `tools: [cc]
steps:
  prepare: |
    printf 'prepared\n' > prepared
  build: |
    test -f prepared
    cc hello.c -o "$BUILD_DIR/hello"
  check: |
    test "$("$BUILD_DIR/hello")" = hello
  install: |
    mkdir -p "$DESTDIR$PREFIX/bin"
    cp "$BUILD_DIR/hello" "$DESTDIR$PREFIX/bin/hello"
`)
	if err := os.WriteFile(filepath.Join(root, "src", "hello.c"), []byte("#include <stdio.h>\nint main(void) { puts(\"hello\"); return 0; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	settings := recipeSettings(t, root)
	settings.Package.Record = true
	result, err := BuildRecipe(context.Background(), recipe, settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "prepared")); !os.IsNotExist(err) {
		t.Fatalf("original source changed: %v", err)
	}
	extracted := t.TempDir()
	if err := pkgarchive.ExtractAuto(result.Archive, extracted); err != nil {
		t.Fatal(err)
	}
	platform, err := Platform()
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(filepath.Join(extracted, "payload", platform, "usr/bin/hello")).Output()
	if err != nil || string(output) != "hello\n" {
		t.Fatalf("%s %v", output, err)
	}
	if _, err := os.Stat(filepath.Join(extracted, "INSTALL.sh")); !os.IsNotExist(err) {
		t.Fatal("build phases leaked into install hooks")
	}
	provenance := result.Metadata["provenance"].(map[string]any)["recipe"].(map[string]any)
	if len(provenance["source_tree_sha256"].(string)) != 64 || len(provenance["recipe_sha256"].(string)) != 64 {
		t.Fatal(provenance)
	}
	events, err := state.ReadHistory(settings.Package.DB, "hello")
	if err != nil || len(events) != 1 {
		t.Fatalf("%v %v", events, err)
	}
	work, err := os.ReadDir(settings.WorkDir)
	if err != nil || len(work) != 0 {
		t.Fatalf("workspace leaked: %v %v", work, err)
	}
}

func TestRecipeFailureDoesNotPackageOrReplace(t *testing.T) {
	root := t.TempDir()
	recipe := writeRecipe(t, root, `steps:
  build: 'printf compiled'
  check: 'echo test-failed >&2; exit 19'
  install: 'touch "$DESTDIR/should-not-exist"'
`)
	settings := recipeSettings(t, root)
	settings.KeepWork = true
	if err := os.MkdirAll(settings.Package.Output, 0755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(settings.Package.Output, "hello-1.0.adpm")
	if err := os.WriteFile(archive, []byte("old release"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildRecipe(context.Background(), recipe, settings); err == nil || !strings.Contains(err.Error(), "check failed") {
		t.Fatalf("%v", err)
	}
	data, err := os.ReadFile(archive)
	if err != nil || string(data) != "old release" {
		t.Fatalf("old archive changed: %s %v", data, err)
	}
	logs, _ := filepath.Glob(filepath.Join(settings.Package.Output, "*.log"))
	if len(logs) != 1 {
		t.Fatal(logs)
	}
	data, err = os.ReadFile(logs[0])
	if err != nil || !bytes.Contains(data, []byte("test-failed")) {
		t.Fatalf("%s %v", data, err)
	}
	matches, _ := filepath.Glob(filepath.Join(settings.WorkDir, "*", "destdir", "should-not-exist"))
	if len(matches) > 0 {
		t.Fatal("install ran after failed tests")
	}
}

func TestRecipeTimeoutAndPreflight(t *testing.T) {
	root := t.TempDir()
	recipe := writeRecipe(t, root, "steps:\n  build: 'sleep 30'\n  install: 'touch \"$DESTDIR/file\"'\n")
	settings := recipeSettings(t, root)
	settings.Timeout = 100 * time.Millisecond
	start := time.Now()
	_, err := BuildRecipe(context.Background(), recipe, settings)
	if err == nil || !strings.Contains(err.Error(), "deadline exceeded") || time.Since(start) > 5*time.Second {
		t.Fatalf("timeout: %v", err)
	}
	settings = recipeSettings(t, root)
	settings.Package.BuildDependencies = []string{"compiler@>=1"}
	if _, err := BuildRecipe(context.Background(), recipe, settings); err == nil || !strings.Contains(err.Error(), "build dependency") {
		t.Fatalf("%v", err)
	}
	settings.Package.BuildDependencies = nil
	settings.Package.Payload = root
	if _, err := BuildRecipe(context.Background(), recipe, settings); err == nil {
		t.Fatal("accepted mixed recipe/payload")
	}
}

func TestRecipeVerifiedArchiveAndTraversal(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "source.tar")
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	content := []byte("hello")
	if err := tw.WriteHeader(&tar.Header{Name: "upstream/input", Mode: 0644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	recipe := filepath.Join(root, "package.yaml")
	text := fmt.Sprintf("schema: 1\nname: fixture\nversion: '1'\nsource:\n  path: source.tar\n  sha256: %s\n  subdir: upstream\nsteps:\n  build: 'test -f input'\n  install: 'cp input \"$DESTDIR/input\"'\n", digest)
	if err := os.WriteFile(recipe, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildRecipe(context.Background(), recipe, recipeSettings(t, root)); err != nil {
		t.Fatal(err)
	}
	text = strings.ReplaceAll(text, digest, strings.Repeat("0", 64))
	if err := os.WriteFile(recipe, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildRecipe(context.Background(), recipe, recipeSettings(t, root)); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("%v", err)
	}
	text = strings.ReplaceAll(text, "subdir: upstream", "subdir: ../outside")
	if err := os.WriteFile(recipe, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadRecipe(recipe); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestRecipeRejectsInvalidInputAndEscapingLinks(t *testing.T) {
	root := t.TempDir()
	recipe := writeRecipe(t, root, "steps:\n  build: 'true'\n  install: 'true'\nunknown: true\n")
	if _, _, err := LoadRecipe(recipe); err == nil {
		t.Fatal("unknown key accepted")
	}
	recipe = writeRecipe(t, root, "environment:\n  DESTDIR: /tmp\nsteps:\n  build: 'true'\n  install: 'true'\n")
	if _, _, err := LoadRecipe(recipe); err == nil {
		t.Fatal("reserved variable accepted")
	}
	recipe = writeRecipe(t, root, "steps:\n  build: 'true'\n  install: 'true'\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "src", "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildRecipe(context.Background(), recipe, recipeSettings(t, root)); err == nil {
		t.Fatal("escaping link accepted")
	}
}

func TestRecipeBuildDependencyVersions(t *testing.T) {
	db := t.TempDir()
	if err := os.Mkdir(filepath.Join(db, "installed"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(db, "installed", "toolchain.json"), []byte(`{"name":"toolchain","version":"2.0","provides":{"compiler":"2.0"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkBuildRequirements([]string{"compiler@>=2"}, db); err != nil {
		t.Fatal(err)
	}
	if err := checkBuildRequirements([]string{"compiler@>=3"}, db); err == nil {
		t.Fatal("accepted unsatisfied version")
	}
}

func TestRecipeRejectsEmptyStagingAndRemovesOldSignatures(t *testing.T) {
	root := t.TempDir()
	recipe := writeRecipe(t, root, "steps:\n  build: 'true'\n  install: 'mkdir -p \"$DESTDIR/usr/bin\"'\n")
	settings := recipeSettings(t, root)
	if _, err := BuildRecipe(context.Background(), recipe, settings); err == nil || !strings.Contains(err.Error(), "no payload files") {
		t.Fatalf("%v", err)
	}
	recipe = writeRecipe(t, root, "steps:\n  build: 'true'\n  install: 'echo hello > \"$DESTDIR/hello\"'\n")
	stale := filepath.Join(settings.Package.Output, "hello-1.0.adpm.adpmsig")
	if err := os.WriteFile(stale, []byte("obsolete"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildRecipe(context.Background(), recipe, settings); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale signature survived: %v", err)
	}
}
