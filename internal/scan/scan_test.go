package scan

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScannerOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, body, status string
		failure            bool
	}{
		{"clean", `{"SchemaVersion":2,"Results":[{"Packages":[{"Name":"demo"}]}]}`, "passed", false},
		{"findings", `{"SchemaVersion":2,"Results":[{"Packages":[{}],"Vulnerabilities":[{}]}]}`, "findings", false},
		{"empty", `{"SchemaVersion":2,"Results":[]}`, "unknown", true},
		{"malformed", `oops`, "error", true},
		{"wrong-schema", `{}`, "error", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := filepath.Join(t.TempDir(), "trivy")
			body := "#!/bin/sh\n[ -z \"$TRIVY_SKIP_FILES\" ] || exit 9\nwhile [ $# -gt 0 ]; do\nif [ \"$1\" = --output ]; then shift; output=$1; fi\nshift\ndone\ncat > \"$output\" <<'REPORT'\n" + tc.body + "\nREPORT\n"
			if err := os.WriteFile(script, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TRIVY_SKIP_FILES", "*")
			r, err := Tree(context.Background(), t.TempDir(), script, true, io.Discard)
			if (err != nil) != tc.failure || r.Status != tc.status {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}
func TestMissingScanner(t *testing.T) {
	r, e := Tree(context.Background(), t.TempDir(), "/nonexistent/adpm-scanner", false, io.Discard)
	if e == nil || r.Status != "error" {
		t.Fatalf("%+v %v", r, e)
	}
}
func TestScannerFailure(t *testing.T) {
	script := filepath.Join(t.TempDir(), "trivy")
	os.WriteFile(script, []byte("#!/bin/sh\nexit 2\n"), 0700)
	_, e := Tree(context.Background(), t.TempDir(), script, false, io.Discard)
	if e == nil || !strings.Contains(e.Error(), "failed") {
		t.Fatal(e)
	}
}
