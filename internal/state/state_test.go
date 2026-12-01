package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildRecordAndEventArePersisted(t *testing.T) {
	db := t.TempDir()
	record := map[string]any{"name": "demo", "version": "1.0.0", "sha256": "abc", "archive_path": "/tmp/demo.adpm"}
	path, err := RecordBuild(db, record)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if stored["sha256"] != "abc" {
		t.Fatalf("build record missing checksum: %s", data)
	}
	history, err := ReadHistory(db, "")
	if err != nil {
		t.Fatal(err)
	}
	if history[0]["action"] != "build" {
		t.Fatalf("history action = %v", history[0]["action"])
	}
}

func TestInstallClaimsOwnershipAndRemovePreservesHistory(t *testing.T) {
	db := t.TempDir()
	files := []string{"/prefix/bin/demo", "/prefix/lib/libdemo.so"}
	if _, err := RecordInstall(db, map[string]any{"name": "demo", "version": "1.0.0", "files": files}, "install", nil); err != nil {
		t.Fatal(err)
	}
	owners, err := ReadOwners(db)
	if err != nil {
		t.Fatal(err)
	}
	claimed := owners["files"].(map[string]any)[files[0]].(map[string]any)
	if claimed["package"] != "demo" {
		t.Fatalf("owner = %v", claimed)
	}
	removed, err := RecordRemove(db, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if removed["version"] != "1.0.0" {
		t.Fatalf("removed version = %v", removed["version"])
	}
	if _, err := os.Stat(filepath.Join(db, "installed", "demo.json")); !os.IsNotExist(err) {
		t.Fatalf("installed record still present: %v", err)
	}
	history, err := ReadHistory(db, "")
	if err != nil {
		t.Fatal(err)
	}
	actions := []string{history[0]["action"].(string), history[1]["action"].(string)}
	if actions[0] != "install" || actions[1] != "remove" {
		t.Fatalf("actions = %v", actions)
	}
	owners, err = ReadOwners(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(owners["files"].(map[string]any)) != 0 {
		t.Fatalf("owners remain: %v", owners["files"])
	}
}

func TestCrossPackageOwnershipConflictIsRejected(t *testing.T) {
	db := t.TempDir()
	path := "/prefix/bin/shared"
	if _, err := RecordInstall(db, map[string]any{"name": "first", "version": "1", "files": []string{path}}, "install", nil); err != nil {
		t.Fatal(err)
	}
	err := CheckOwnership(db, "second", []string{path})
	conflict, ok := err.(*OwnershipConflict)
	if !ok || conflict.Package != "first" {
		t.Fatalf("expected ownership conflict, got %v", err)
	}
	owners, err := ReadOwners(db)
	if err != nil {
		t.Fatal(err)
	}
	claimed := owners["files"].(map[string]any)[path].(map[string]any)
	if claimed["package"] != "first" {
		t.Fatalf("owner changed to %v", claimed)
	}
}

func TestSamePackageCanReplaceItsOwnFiles(t *testing.T) {
	db := t.TempDir()
	path := "/prefix/bin/demo"
	record := map[string]any{"name": "demo", "version": "1", "files": []string{path}}
	if _, err := RecordInstall(db, record, "install", nil); err != nil {
		t.Fatal(err)
	}
	if err := CheckOwnership(db, "demo", []string{path}); err != nil {
		t.Fatal(err)
	}
	record["version"] = "2"
	if _, err := RecordInstall(db, record, "upgrade", nil); err != nil {
		t.Fatal(err)
	}
	owners, err := ReadOwners(db)
	if err != nil {
		t.Fatal(err)
	}
	claimed := owners["files"].(map[string]any)[path].(map[string]any)
	if claimed["version"] != "2" {
		t.Fatalf("version = %v", claimed["version"])
	}
}

func TestLegacyInstalledRecordRemainsReadable(t *testing.T) {
	db := t.TempDir()
	installed := filepath.Join(db, "installed")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, "legacy.json"), []byte(`{"name":"legacy","version":"1","files":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	record, err := ReadInstalled(db, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if record["version"] != "1" {
		t.Fatalf("version = %v", record["version"])
	}
}

func TestRollbackEventIsAppendOnly(t *testing.T) {
	db := t.TempDir()
	if _, err := AppendEvent(db, "rollback", "demo", "1.0.0", map[string]any{"from_version": "2.0.0"}); err != nil {
		t.Fatal(err)
	}
	history, err := ReadHistory(db, "")
	if err != nil {
		t.Fatal(err)
	}
	if history[0]["action"] != "rollback" || history[0]["from_version"] != "2.0.0" {
		t.Fatalf("event = %v", history[0])
	}
	again, err := ReadHistory(db, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 {
		t.Fatalf("history was rewritten: %d events", len(again))
	}
}

func TestRejectsBadIdentityAndChecksum(t *testing.T) {
	db := t.TempDir()
	if _, err := RecordInstall(db, map[string]any{"name": "../escape", "version": "1", "files": []string{}}, "install", nil); err == nil {
		t.Fatal("path-like package name was accepted")
	}
	if _, err := RecordBuild(db, map[string]any{"name": "demo", "version": "1", "sha256": "zz"}); err == nil {
		t.Fatal("non-hex checksum was accepted")
	}
	if _, err := RecordBuild(db, map[string]any{"name": "demo", "version": "1", "sha256": "ab"}); err == nil {
		t.Fatal("short checksum was accepted")
	}
}
