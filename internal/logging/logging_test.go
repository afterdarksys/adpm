package logging

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func readEvents(t *testing.T, path string) []Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	var events []Event
	for decoder.More() {
		var e Event
		if err := decoder.Decode(&e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	return events
}

func TestEventsAndRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "actions.jsonl")
	l, err := New(path, "info", "adpm repo refresh")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := l.Finish(1); err != nil {
		t.Fatal(err)
	}
	start, end := readEvents(t, path+".1"), readEvents(t, path)
	if len(start) != 1 || len(end) != 1 || start[0].InvocationID != end[0].InvocationID || end[0].Level != "error" || *end[0].ExitCode != 1 || end[0].DurationMS == nil {
		t.Fatalf("%+v %+v", start, end)
	}
}

func TestErrorThresholdAndConcurrentWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "actions.jsonl")
	l, err := New(path, "error", "adpm install")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Start(); err != nil {
		t.Fatal(err)
	}
	if err := l.Finish(0); err != nil {
		t.Fatal(err)
	}
	if events := readEvents(t, path); len(events) != 0 {
		t.Fatal(events)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := l.Finish(1); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if events := readEvents(t, path); len(events) != 20 {
		t.Fatalf("got %d events", len(events))
	}
}

func TestUnsafeDestinations(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.WriteFile(real, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := New(link, "info", "adpm"); err == nil {
		t.Fatal("accepted symlink")
	}
	if _, err := New("relative.log", "info", "adpm"); err == nil {
		t.Fatal("accepted relative path")
	}
	if _, err := New(real, "debug", "adpm"); err == nil {
		t.Fatal("accepted invalid threshold")
	}
	if err := os.Chmod(real, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := New(real, "info", "adpm"); err == nil {
		t.Fatal("accepted writable file")
	}
}
