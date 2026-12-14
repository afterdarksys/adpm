package advisory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestInventoryAdvisoriesAndThreatEnrichment(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/query":
			if r.Method != "POST" {
				t.Error("query not POST")
			}
			var request struct {
				Version string
				Package struct{ Name string }
				Page    string `json:"page_token"`
			}
			json.NewDecoder(r.Body).Decode(&request)
			if request.Package.Name == "safe" {
				fmt.Fprint(w, `{}`)
				return
			}
			if request.Version != "1.0" {
				t.Errorf("wrong installed version %s", request.Version)
			}
			if request.Page == "" {
				fmt.Fprint(w, `{"vulns":[{"id":"GHSA-demo","aliases":["CVE-2025-12345"],"summary":"demo"},{"id":"withdrawn","withdrawn":"2025-01-01T00:00:00Z"}],"next_page_token":"page2"}`)
			} else {
				fmt.Fprint(w, `{"vulns":[{"id":"GHSA-demo","aliases":["CVE-2025-12345"]}]}`)
			}
		case "/kev":
			fmt.Fprint(w, `{"catalogVersion":"1","vulnerabilities":[{"cveID":"CVE-2025-12345"}]}`)
		case "/zero":
			fmt.Fprint(w, `{"version":1,"confirmed_zero_days":[{"cve":"CVE-2025-12345","source":"https://vendor.example/advisory"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := Client{CacheDir: t.TempDir(), HTTP: server.Client(), OSV: server.URL + "/query", KEV: server.URL + "/kev", ZeroDayURL: server.URL + "/zero"}
	inventory := []Installed{{Name: "vulnerable", Version: "1.0", Source: "adpm", Identity: Identity{Name: "vulnerable", Version: "1.0", Ecosystem: "PyPI"}}, {Name: "safe", Version: "2", Source: "adpm", Identity: Identity{Name: "safe", Version: "2", Ecosystem: "PyPI"}}, {Name: "unmapped", Version: "1", Source: "adpm"}}
	report, err := c.Check(context.Background(), inventory)
	if err != nil {
		t.Fatal(err)
	}
	if report.Affected != 1 || report.Unknown != 1 || len(report.Packages[0].Findings) != 1 || report.Packages[1].Status != "no-known-advisories" {
		t.Fatalf("%+v", report)
	}
	f := report.Packages[0].Findings[0]
	if f.Exploited == nil || !*f.Exploited || f.ZeroDay == nil || !*f.ZeroDay || f.ZeroDaySource == "" {
		t.Fatalf("%+v", f)
	}
	before := requests.Load()
	c.Offline = true
	if _, err := c.Check(context.Background(), inventory); err != nil {
		t.Fatal(err)
	}
	if before != requests.Load() {
		t.Fatal("offline contacted sources")
	}
	c.MaxAge = time.Nanosecond
	stale, err := c.Check(context.Background(), inventory)
	if err == nil || stale.Unknown != 3 {
		t.Fatalf("stale treated as clean: %+v %v", stale, err)
	}
}
func TestKEVDoesNotImplyZeroDayAndFailuresStayUnknown(t *testing.T) {
	var fail atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "unavailable", 503)
			return
		}
		if r.URL.Path == "/query" {
			fmt.Fprint(w, `{"vulns":[{"id":"CVE-2025-12345"}]}`)
		} else {
			fmt.Fprint(w, `{"catalogVersion":"1","vulnerabilities":[{"cveID":"CVE-2025-12345"}]}`)
		}
	}))
	defer server.Close()
	c := Client{CacheDir: t.TempDir(), HTTP: server.Client(), OSV: server.URL + "/query", KEV: server.URL + "/kev"}
	inventory := []Installed{{Name: "demo", Identity: Identity{Name: "demo", Version: "1", Ecosystem: "PyPI"}}}
	report, err := c.Check(context.Background(), inventory)
	if err != nil {
		t.Fatal(err)
	}
	if report.Packages[0].Findings[0].ZeroDay != nil {
		t.Fatal("inferred zero-day from KEV")
	}
	fail.Store(true)
	c.Refresh = true
	report, err = c.Check(context.Background(), inventory)
	if err == nil || report.Unknown != 1 || report.Affected != 0 {
		t.Fatalf("failed refresh silently used cache: %+v %v", report, err)
	}
	c.Refresh = false
	c.Offline = true
	if _, err := c.Check(context.Background(), inventory); err != nil {
		t.Fatal("failed refresh destroyed explicit offline cache", err)
	}
}
func TestInvalidResponsesAndIdentity(t *testing.T) {
	for _, id := range []Identity{{PURL: "pkg:generic/demo@1"}, {Name: "demo", Version: "1"}, {PURL: "pkg:pypi/demo@1", Version: "1"}} {
		if id.Valid() {
			t.Fatalf("ambiguous identity accepted %+v", id)
		}
	}
	for _, body := range []string{`null`, `[]`, `{"vulns":[{}]}`, `{"vulns":[],"next_page_token":"same"}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
			defer server.Close()
			c := Client{CacheDir: t.TempDir(), HTTP: server.Client(), OSV: server.URL}
			if _, _, err := c.query(context.Background(), Identity{Name: "demo", Version: "1", Ecosystem: "PyPI"}); err == nil {
				t.Fatal("accepted malformed/incomplete result")
			}
		})
	}
}
func TestNativeDebianSourceVersions(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "etc"), 0755)
	os.WriteFile(filepath.Join(root, "etc/os-release"), []byte("ID=ubuntu\nVERSION_ID=\"22.04\"\nVERSION=\"22.04 LTS\"\n"), 0644)
	rows, err := Native(context.Background(), root, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name != "dpkg-query" || !strings.Contains(strings.Join(args, " "), root) {
			t.Fatal("wrong native root")
		}
		return []byte("installed\tlibssl3\t3.0.2-1ubuntu1.2\topenssl\t3.0.2-1ubuntu1.2\nconfig-files\tremoved\t1\tremoved\t1\n"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Identity.Name != "openssl" || rows[0].Identity.Ecosystem != "Ubuntu:22.04:LTS" || rows[0].Identity.Version != "3.0.2-1ubuntu1.2" {
		t.Fatalf("%+v", rows)
	}
}
func TestArchUsesNativeVersionsAndReportsIncompleteRanges(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"name":"AVG-1","packages":["demo"],"affected":"1-1","fixed":"2-1","issues":["CVE-2025-12345"]}]`)
	}))
	defer server.Close()
	c := Client{CacheDir: t.TempDir(), HTTP: server.Client(), Arch: server.URL, CompareArch: func(a, b string) (int, error) { return strings.Compare(a, b), nil }}
	findings, _, err := c.query(context.Background(), Identity{Name: "demo", Version: "1-1", Ecosystem: "Arch Linux"})
	if err != nil || len(findings) != 1 {
		t.Fatalf("%v %v", findings, err)
	}
	findings, _, err = c.query(context.Background(), Identity{Name: "demo", Version: "2-1", Ecosystem: "Arch Linux"})
	if err != nil || len(findings) != 0 {
		t.Fatalf("%v %v", findings, err)
	}
	if _, _, err = c.query(context.Background(), Identity{Name: "demo", Version: "0-1", Ecosystem: "Arch Linux"}); err == nil {
		t.Fatal("guessed lower affected boundary")
	}
}
