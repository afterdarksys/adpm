package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/afterdarksys/adpm/internal/systembuild"
)

func TestTemplateSystemCLI(t *testing.T) {
	dir := t.TempDir()
	run := func(wantOK bool, args ...string) []byte {
		t.Helper()
		command := exec.Command(os.Args[0], append([]string{"-test.run=^TestLoggingCLIHelper$", "--"}, args...)...)
		command.Env = append(os.Environ(), "ADPM_LOG_TEST_HELPER=1", "HOME="+dir, "ADPM_CONFIG=", "ADPM_AUTO_CONFIG=", "ADPM_LOG_FILE=", "ADPM_DB="+filepath.Join(dir, "db"))
		data, err := command.CombinedOutput()
		if (err == nil) != wantOK {
			t.Fatalf("%v: %v\n%s", args, err, data)
		}
		return data
	}
	source := filepath.Join(dir, "source")
	os.MkdirAll(filepath.Join(source, "usr/share"), 0755)
	os.WriteFile(filepath.Join(source, "usr/share/hello"), []byte("hello"), 0644)
	recipe := filepath.Join(dir, "package.yaml")
	os.WriteFile(recipe, []byte("schema: 1\nkind: package\nextends: builtin:prebuilt\nvalues: {name: hello, version: '1', source: source}\n"), 0600)
	templateLock := filepath.Join(dir, "template.lock.json")
	run(true, "template", "validate", recipe, "--lock", templateLock)
	repo := filepath.Join(dir, "repo")
	run(true, "build", "--template", recipe, "--locked", templateLock, "--output", repo, "--platform", "linux-x86_64", "--compress", "gzip", "--no-record-build")
	run(false, "build", "--template", recipe, "--locked", templateLock, "--set", "version=2", "--output", repo)
	run(true, "repo", "generate", repo)
	system := filepath.Join(dir, "system.yaml")
	os.WriteFile(system, []byte("schema: 1\nkind: system\nextends: builtin:base-system\nvalues: {name: server, platform: linux-x86_64}\nsystem:\n  repositories: [repo]\n  packages: [hello]\n  files:\n    - path: etc/hostname\n      content: server\n"), 0600)
	lockPath := filepath.Join(dir, "system.lock.json")
	run(true, "system", "plan", system, "--output", lockPath)
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	var lock systembuild.Lock
	if err = json.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	if len(lock.Packages) != 1 || len(lock.Packages[0].SHA256) != 64 {
		t.Fatalf("%+v", lock)
	}
	root := filepath.Join(dir, "root")
	run(true, "system", "build", system, "--locked", lockPath, "--output", root)
	data, err = os.ReadFile(filepath.Join(root, "usr/share/hello"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("%s: %v", data, err)
	}
	run(true, "install", "--root", root, "--list")
	// A newer version in the repository must not change the locked selection.
	run(true, "build", "--template", recipe, "--set", "version=2", "--output", repo, "--platform", "linux-x86_64", "--compress", "gzip", "--no-record-build")
	run(true, "repo", "generate", repo)
	run(true, "system", "build", system, "--locked", lockPath, "--output", filepath.Join(dir, "root2"))
	// Artifact drift fails without publishing a root.
	os.WriteFile(filepath.Join(repo, "hello-1.adpm"), []byte("tampered"), 0644)
	failed := filepath.Join(dir, "failed")
	run(false, "system", "build", system, "--locked", lockPath, "--output", failed)
	if _, err = os.Stat(failed); !os.IsNotExist(err) {
		t.Fatal("published failed system")
	}
}
