package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/afterdarksys/adpm/internal/build"
	"github.com/afterdarksys/adpm/internal/state"
)

func maintenanceArchive(t *testing.T, name, version string, files map[string]string, configs, dependencies, replaces []string, post string) string {
	t.Helper()
	payload := t.TempDir()
	for path, contents := range files {
		dest := filepath.Join(payload, path)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	opts := build.Options{Name: name, Version: version, Platform: "linux-x86_64", Payload: payload, Output: t.TempDir(), Compress: "gzip", NoHooks: post == "", ConfigFiles: configs, Dependencies: dependencies, Replaces: replaces}
	if post != "" {
		script := filepath.Join(t.TempDir(), "post.sh")
		os.WriteFile(script, []byte(post), 0700)
		opts.Postinstall = script
	}
	r, err := build.Build(opts)
	if err != nil {
		t.Fatal(err)
	}
	return r.Archive
}
func maintenanceRoot(t *testing.T) Options {
	return Options{Root: t.TempDir(), TargetPlatform: "linux-x86_64"}
}
func readWant(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s: %q want %q (%v)", path, got, want, err)
	}
}
func TestConfigMergeConflictAndRemoval(t *testing.T) {
	o := maintenanceRoot(t)
	name := "service"
	rel := "etc/service.conf"
	dest := filepath.Join(o.Root, rel)
	first := maintenanceArchive(t, name, "1", map[string]string{rel: "port=80\nworkers=2\n"}, []string{rel}, nil, nil, "")
	if err := o.Install(first); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(dest, []byte("port=8080\nworkers=2\n"), 0600)
	os.Chmod(dest, 0600)
	second := maintenanceArchive(t, name, "2", map[string]string{rel: "port=80\nworkers=4\n"}, []string{rel}, nil, nil, "")
	if err := o.Upgrade(second); err != nil {
		t.Fatal(err)
	}
	readWant(t, dest, "port=8080\nworkers=4\n")
	info, _ := os.Stat(dest)
	if info.Mode().Perm() != 0600 {
		t.Fatal("lost config mode")
	}
	third := maintenanceArchive(t, name, "3", map[string]string{rel: "port=443\nworkers=4\n"}, []string{rel}, nil, nil, "")
	if err := o.Upgrade(third); err != nil {
		t.Fatal(err)
	}
	readWant(t, dest, "port=8080\nworkers=4\n")
	readWant(t, dest+".adpmnew", "port=443\nworkers=4\n")
	fourth := maintenanceArchive(t, name, "4", map[string]string{rel: "port=8443\nworkers=4\n"}, []string{rel}, nil, nil, "")
	if err := o.Upgrade(fourth); err == nil {
		t.Fatal("overwrote unreviewed proposal")
	}
	if err := o.Uninstall(name); err != nil {
		t.Fatal(err)
	}
	readWant(t, dest, "port=8080\nworkers=4\n")
	readWant(t, dest+".adpmnew", "port=443\nworkers=4\n")
}
func TestResolvedConfigsAndConflictRecovery(t *testing.T) {
	o := maintenanceRoot(t)
	rel := "etc/service.conf"
	dest := filepath.Join(o.Root, rel)
	first := maintenanceArchive(t, "service", "1", map[string]string{rel: "a=1\nb=1\n"}, []string{rel}, nil, nil, "")
	if err := o.ResolveInstall([]string{"service"}, []string{catalogWith(t, first)}, false); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(dest, []byte("a=local\nb=1\n"), 0644)
	second := maintenanceArchive(t, "service", "2", map[string]string{rel: "a=vendor\nb=1\n"}, []string{rel}, nil, nil, "exit 7\n")
	if err := o.ResolveInstall([]string{"service@=2"}, []string{catalogWith(t, second)}, false); err == nil {
		t.Fatal("failing configure succeeded")
	}
	readWant(t, dest, "a=local\nb=1\n")
	if _, err := os.Stat(dest + ".adpmnew"); !os.IsNotExist(err) {
		t.Fatal("proposal survived failed transaction")
	}
}
func TestRuntimeCycleUnpackedBeforeConfigureAndRemovedTogether(t *testing.T) {
	o := maintenanceRoot(t)
	a := maintenanceArchive(t, "a", "1", map[string]string{"usr/bin/a": "a"}, nil, []string{"b"}, nil, "test -f \"$ADPM_ROOT/usr/bin/b\"\n")
	b := maintenanceArchive(t, "b", "1", map[string]string{"usr/bin/b": "b"}, nil, []string{"a"}, nil, "test -f \"$ADPM_ROOT/usr/bin/a\"\n")
	if err := o.ResolveInstall([]string{"a"}, []string{catalogWith(t, a, b)}, false); err != nil {
		t.Fatal(err)
	}
	if err := o.Uninstall("a"); err == nil {
		t.Fatal("broke reverse dependency")
	}
	if err := o.Remove([]string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	db, _, _ := o.paths()
	records, err := state.ListInstalled(db)
	if err != nil || len(records) != 0 {
		t.Fatalf("%v %v", records, err)
	}
}
func TestReplacementOwnershipAndRecovery(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			o := maintenanceRoot(t)
			old := maintenanceArchive(t, "old", "1", map[string]string{"usr/bin/tool": "old"}, nil, nil, nil, "")
			if err := o.Install(old); err != nil {
				t.Fatal(err)
			}
			post := ""
			if fail {
				post = "exit 9\n"
			}
			replacement := maintenanceArchive(t, "new", "1", map[string]string{"usr/bin/tool": "new"}, nil, nil, []string{"old@<2"}, post)
			err := o.ResolveInstall([]string{"new"}, []string{catalogWith(t, replacement)}, false)
			if (err != nil) != fail {
				t.Fatal(err)
			}
			db, _, _ := o.paths()
			record, e := state.ReadInstalled(db, "old")
			if e != nil {
				t.Fatal(e)
			}
			if fail {
				readWant(t, filepath.Join(o.Root, "usr/bin/tool"), "old")
				if record == nil {
					t.Fatal("old ledger lost")
				}
			} else {
				readWant(t, filepath.Join(o.Root, "usr/bin/tool"), "new")
				if record != nil {
					t.Fatal("replacement retained old ledger")
				}
			}
		})
	}
}
func TestMergeConservative(t *testing.T) {
	for _, tc := range []struct {
		base, local, vendor, want string
		conflict                  bool
	}{
		{"a\nb\n", "a\nb\n", "x\nb\n", "x\nb\n", false},
		{"a\nb\n", "x\nb\n", "a\ny\n", "x\ny\n", false},
		{"a\n", "x\n", "y\n", "x\n", true},
		{"a\x00", "b\x00", "c\x00", "b\x00", true},
	} {
		got, conflict := mergeConfig([]byte(tc.base), []byte(tc.local), []byte(tc.vendor))
		if string(got) != tc.want || conflict != tc.conflict {
			t.Fatalf("%q %v", got, conflict)
		}
	}
}

// Only the test binary installs a checkpoint callback; the CLI has no fault flag.
func TestMaintenanceCrashHelper(t *testing.T) {
	if os.Getenv("ADPM_MAINTENANCE_CHILD") != "1" {
		return
	}
	o := Options{Root: os.Getenv("ADPM_TEST_ROOT"), TargetPlatform: "linux-x86_64", checkpoint: func(phase string) {
		if phase == os.Getenv("ADPM_TEST_PHASE") {
			os.Exit(87)
		}
	}}
	var err error
	switch os.Getenv("ADPM_TEST_ACTION") {
	case "upgrade-set":
		err = o.ResolveInstall([]string{"a@=2"}, []string{os.Getenv("ADPM_TEST_REPO")}, false)
	case "remove":
		err = o.Remove([]string{"a", "b"})
	case "rollback":
		err = o.Rollback("a")
	case "upgrade":
		err = o.Upgrade(os.Getenv("ADPM_TEST_ARCHIVE"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(88)
	}
	os.Exit(89)
}
func crash(t *testing.T, o Options, action, phase, repo, archive string) {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestMaintenanceCrashHelper$")
	command.Env = append(os.Environ(), "ADPM_MAINTENANCE_CHILD=1", "ADPM_TEST_ROOT="+o.Root, "ADPM_TEST_ACTION="+action, "ADPM_TEST_PHASE="+phase, "ADPM_TEST_REPO="+repo, "ADPM_TEST_ARCHIVE="+archive, "TMPDIR="+t.TempDir())
	output, err := command.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 87 {
		t.Fatalf("checkpoint did not exit: %s %v", output, err)
	}
}
func TestProcessInterruptionRecovery(t *testing.T) {
	for _, action := range []string{"journal", "upgrade-set", "remove", "rollback", "committed"} {
		t.Run(action, func(t *testing.T) {
			o := maintenanceRoot(t)
			a := maintenanceArchive(t, "a", "1", map[string]string{"usr/bin/a": "a1"}, nil, nil, nil, "")
			b := maintenanceArchive(t, "b", "1", map[string]string{"usr/bin/b": "b1"}, nil, nil, nil, "")
			if err := o.ResolveInstall([]string{"a", "b"}, []string{catalogWith(t, a, b)}, false); err != nil {
				t.Fatal(err)
			}
			a2 := maintenanceArchive(t, "a", "2", map[string]string{"usr/bin/a": "a2", "usr/bin/new": "new"}, nil, nil, nil, "")
			b2 := maintenanceArchive(t, "b", "2", map[string]string{"usr/bin/b": "b2"}, nil, nil, nil, "")
			db, _, _ := o.paths()
			if action == "rollback" {
				if err := o.Upgrade(a2); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.ReadFile(filepath.Join(db, "owners.json"))
			switch action {
			case "journal":
				crash(t, o, "upgrade", "journal", "", a2)
			case "upgrade-set":
				a2 = maintenanceArchive(t, "a", "2", map[string]string{"usr/bin/a": "a2"}, nil, []string{"b@=2"}, nil, "")
				crash(t, o, action, "unpacked", catalogWith(t, a2, b2), "")
			case "remove":
				crash(t, o, action, "remove-file", "", "")
			case "rollback":
				crash(t, o, action, "rollback-file", "", "")
			case "committed":
				crash(t, o, "upgrade", "committed", "", a2)
			}
			if err := o.Uninstall("b"); err == nil {
				t.Fatal("mutation allowed with pending journal")
			}
			if err := o.Recover(); err != nil {
				t.Fatal(err)
			}
			want := "a1"
			if action == "rollback" || action == "committed" {
				want = "a2"
			}
			readWant(t, filepath.Join(o.Root, "usr/bin/a"), want)
			readWant(t, filepath.Join(o.Root, "usr/bin/b"), "b1")
			record, err := state.ReadInstalled(db, "a")
			if err != nil {
				t.Fatal(err)
			}
			version := "1"
			if want == "a2" {
				version = "2"
			}
			if record["version"] != version {
				t.Fatalf("installed ledger not recovered: %v", record["version"])
			}
			if action != "committed" {
				after, _ := os.ReadFile(filepath.Join(db, "owners.json"))
				var x, y any
				json.Unmarshal(before, &x)
				json.Unmarshal(after, &y)
				xb, _ := json.Marshal(x)
				yb, _ := json.Marshal(y)
				if !bytes.Equal(xb, yb) {
					t.Fatal("ownership changed after recovery")
				}
			}
			if err := o.Remove([]string{"a", "b"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFailedUpgradeRetainsPreviousRollback(t *testing.T) {
	o := maintenanceRoot(t)
	first := maintenanceArchive(t, "a", "1", map[string]string{"usr/bin/a": "one"}, nil, nil, nil, "")
	second := maintenanceArchive(t, "a", "2", map[string]string{"usr/bin/a": "two"}, nil, nil, nil, "")
	third := maintenanceArchive(t, "a", "3", map[string]string{"usr/bin/a": "three"}, nil, nil, nil, "exit 7\n")
	if err := o.Install(first); err != nil {
		t.Fatal(err)
	}
	if err := o.Upgrade(second); err != nil {
		t.Fatal(err)
	}
	if err := o.Upgrade(third); err == nil {
		t.Fatal("failure accepted")
	}
	if err := o.Rollback("a"); err != nil {
		t.Fatal(err)
	}
	readWant(t, filepath.Join(o.Root, "usr/bin/a"), "one")
}

func TestLaterConfigureHookCannotBypassEarlierPermissions(t *testing.T) {
	o := maintenanceRoot(t)
	a := maintenanceArchive(t, "a", "1", map[string]string{"usr/bin/a": "a"}, nil, nil, nil, "")
	b := maintenanceArchive(t, "b", "1", map[string]string{"usr/bin/b": "b"}, nil, []string{"a"}, nil, "chmod 0777 \"$ADPM_ROOT/usr/bin/a\"\n")
	if err := o.ResolveInstall([]string{"b"}, []string{catalogWith(t, a, b)}, false); err == nil {
		t.Fatal("late hook bypassed permission validation")
	}
	if _, err := os.Stat(filepath.Join(o.Root, "usr/bin/a")); !os.IsNotExist(err) {
		t.Fatal("failed transaction left payload")
	}
}
