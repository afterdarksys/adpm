// Package advisory checks exact installed identities against external advisory
// services. No match means no known advisories, never proof of safety.
package advisory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/afterdarksys/adpm/internal/permissions"
)

const OSVURL = "https://api.osv.dev/v1/query"
const KEVURL = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"

type Identity struct {
	Name      string `json:"name,omitempty"`
	Ecosystem string `json:"ecosystem,omitempty"`
	Version   string `json:"version,omitempty"`
	PURL      string `json:"purl,omitempty"`
}
type Installed struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Parent   string   `json:"parent,omitempty"`
	Source   string   `json:"source"`
	Identity Identity `json:"identity"`
	Unknown  string   `json:"unknown,omitempty"`
}
type Finding struct {
	ID            string   `json:"id"`
	Aliases       []string `json:"aliases,omitempty"`
	Summary       string   `json:"summary,omitempty"`
	URL           string   `json:"url"`
	Exploited     *bool    `json:"known_exploited"`
	ZeroDay       *bool    `json:"confirmed_zero_day"`
	ZeroDaySource string   `json:"zero_day_source,omitempty"`
}
type Row struct {
	Installed
	Status    string    `json:"status"`
	Findings  []Finding `json:"findings"`
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitempty"`
}
type Report struct {
	Packages []Row                `json:"packages"`
	Errors   []string             `json:"errors"`
	Sources  map[string]time.Time `json:"sources"`
	Unknown  int                  `json:"unknown"`
	Affected int                  `json:"affected"`
}
type Client struct {
	Arch                 string
	CompareArch          func(string, string) (int, error)
	CacheDir             string
	Offline, Refresh     bool
	MaxAge               time.Duration
	HTTP                 *http.Client
	OSV, KEV, ZeroDayURL string
}
type cached struct {
	Fetched time.Time       `json:"fetched"`
	Data    json.RawMessage `json:"data"`
}

func (i Identity) Valid() bool {
	if i.PURL != "" {
		if !strings.HasPrefix(i.PURL, "pkg:") || strings.HasPrefix(i.PURL, "pkg:generic/") || i.Name != "" || i.Ecosystem != "" {
			return false
		}
		path := strings.Split(strings.Split(i.PURL, "?")[0], "#")[0]
		at := strings.LastIndex(path, "@")
		versioned := at > strings.LastIndex(path, "/")
		if versioned && at == len(path)-1 {
			return false
		}
		return (versioned && i.Version == "") || (!versioned && i.Version != "")
	}
	return i.Name != "" && i.Ecosystem != "" && i.Version != ""
}
func (c Client) fetch(ctx context.Context, endpoint string, payload any) (cached, error) {
	var empty cached
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return empty, fmt.Errorf("advisory source must be HTTPS")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return empty, err
	}
	key := sha256.Sum256(append([]byte(endpoint+"\n"), body...))
	if c.CacheDir == "" {
		return empty, fmt.Errorf("advisory cache is required")
	}
	if err := os.MkdirAll(c.CacheDir, 0700); err != nil {
		return empty, err
	}
	if err := permissions.TrustedTree(c.CacheDir); err != nil {
		return empty, err
	}
	path := filepath.Join(c.CacheDir, fmt.Sprintf("%x.json", key))
	maxAge := c.MaxAge
	if maxAge == 0 {
		maxAge = 24 * time.Hour
	}
	if data, err := limitedRead(path); err == nil {
		var entry cached
		if json.Unmarshal(data, &entry) != nil || !json.Valid(entry.Data) || entry.Fetched.IsZero() {
			return empty, fmt.Errorf("corrupt advisory cache")
		}
		if time.Since(entry.Fetched) < 0 {
			return empty, fmt.Errorf("advisory cache timestamp is in the future")
		}
		if !c.Refresh && time.Since(entry.Fetched) <= maxAge {
			return entry, nil
		}
		if c.Offline {
			return empty, fmt.Errorf("offline advisory cache is stale; refresh online")
		}
	} else if !os.IsNotExist(err) {
		return empty, err
	}
	if c.Offline {
		return empty, fmt.Errorf("offline advisory cache entry unavailable")
	}
	client := http.Client{Timeout: 30 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	if client.Timeout <= 0 || client.Timeout > 30*time.Second {
		client.Timeout = 30 * time.Second
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || req.URL.Scheme != "https" || req.URL.Host != u.Host || req.URL.User != nil {
			return fmt.Errorf("advisory redirect outside trusted origin")
		}
		return nil
	}
	method := http.MethodGet
	var reader io.Reader
	if payload != nil {
		method = http.MethodPost
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return empty, err
	}
	req.Header.Set("User-Agent", "adpm-security")
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return empty, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return empty, fmt.Errorf("advisory source returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (16<<20)+1))
	if err != nil {
		return empty, err
	}
	if len(data) > 16<<20 || !json.Valid(data) {
		return empty, fmt.Errorf("invalid or oversized advisory response")
	}
	entry := cached{time.Now().UTC(), data}
	encoded, _ := json.Marshal(entry)
	f, err := os.CreateTemp(c.CacheDir, ".feed-")
	if err != nil {
		return empty, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(encoded)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return empty, err
	}
	if closeErr != nil {
		return empty, closeErr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return empty, err
	}
	return entry, nil
}
func limitedRead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid advisory cache file")
	}
	data, err := io.ReadAll(io.LimitReader(f, (17<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 17<<20 {
		return nil, fmt.Errorf("oversized advisory cache")
	}
	return data, nil
}

func (c Client) query(ctx context.Context, id Identity) ([]Finding, time.Time, error) {
	if id.Ecosystem == "Arch Linux" {
		return c.queryArch(ctx, id)
	}
	endpoint := c.OSV
	if endpoint == "" {
		endpoint = OSVURL
	}
	pkg := map[string]string{}
	if id.PURL != "" {
		pkg["purl"] = id.PURL
	} else {
		pkg["name"], pkg["ecosystem"] = id.Name, id.Ecosystem
	}
	request := map[string]any{"package": pkg}
	if id.Version != "" {
		request["version"] = id.Version
	}
	var findings []Finding
	seen := map[string]bool{}
	tokens := map[string]bool{}
	var fetched time.Time
	for page := 0; page < 20; page++ {
		entry, err := c.fetch(ctx, endpoint, request)
		if err != nil {
			return findings, fetched, err
		}
		if fetched.IsZero() || entry.Fetched.Before(fetched) {
			fetched = entry.Fetched
		}
		if len(bytes.TrimSpace(entry.Data)) == 0 || bytes.TrimSpace(entry.Data)[0] != '{' {
			return findings, fetched, fmt.Errorf("invalid OSV response object")
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(entry.Data, &fields); err != nil {
			return findings, fetched, err
		}
		if fields["error"] != nil || fields["message"] != nil {
			return findings, fetched, fmt.Errorf("OSV returned an error object")
		}
		var response struct {
			Vulns []struct {
				ID        string   `json:"id"`
				Aliases   []string `json:"aliases"`
				Summary   string   `json:"summary"`
				Withdrawn string   `json:"withdrawn"`
			}
			Next string `json:"next_page_token"`
		}
		if err := json.Unmarshal(entry.Data, &response); err != nil {
			return findings, fetched, err
		}
		for _, v := range response.Vulns {
			if v.ID == "" {
				return findings, fetched, fmt.Errorf("advisory missing ID")
			}
			if v.Withdrawn != "" || seen[v.ID] {
				continue
			}
			seen[v.ID] = true
			findings = append(findings, Finding{ID: v.ID, Aliases: v.Aliases, Summary: v.Summary, URL: "https://osv.dev/vulnerability/" + url.PathEscape(v.ID)})
		}
		if response.Next == "" {
			return findings, fetched, nil
		}
		if tokens[response.Next] {
			return findings, fetched, fmt.Errorf("repeating advisory pagination token")
		}
		tokens[response.Next] = true
		request["page_token"] = response.Next
	}
	return findings, fetched, fmt.Errorf("advisory pagination exceeded limit")
}

func (c Client) Check(ctx context.Context, installed []Installed) (Report, error) {
	report := Report{Packages: []Row{}, Errors: []string{}, Sources: map[string]time.Time{}}
	if len(installed) > 10000 {
		return report, fmt.Errorf("inventory exceeds 10000 components")
	}
	type answer struct {
		findings []Finding
		at       time.Time
		err      error
	}
	answers := make([]answer, len(installed))
	limit := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, pkg := range installed {
		if pkg.Unknown != "" || !pkg.Identity.Valid() {
			continue
		}
		wg.Add(1)
		go func(i int, pkg Installed) {
			defer wg.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			answers[i].findings, answers[i].at, answers[i].err = c.query(ctx, pkg.Identity)
		}(i, pkg)
	}
	wg.Wait()
	for index, pkg := range installed {
		row := Row{Installed: pkg, Status: "unknown", Findings: []Finding{}}
		if pkg.Unknown != "" || !pkg.Identity.Valid() {
			row.Error = pkg.Unknown
			if row.Error == "" {
				row.Error = "missing exact upstream ecosystem/version identity"
			}
			report.Unknown++
			report.Packages = append(report.Packages, row)
			continue
		}
		findings, at, err := answers[index].findings, answers[index].at, answers[index].err
		row.CheckedAt = at
		if err != nil {
			row.Error = err.Error()
			if len(findings) > 0 {
				row.Status = "affected"
				row.Findings = findings
				report.Affected++
			}
			report.Unknown++
			report.Errors = append(report.Errors, pkg.Name+": "+err.Error())
		} else {
			row.Status = "no-known-advisories"
			if len(findings) > 0 {
				row.Status = "affected"
				row.Findings = findings
				report.Affected++
			}
			endpoint := c.OSV
			if endpoint == "" {
				endpoint = OSVURL
			}
			if pkg.Identity.Ecosystem == "Arch Linux" {
				endpoint = c.Arch
				if endpoint == "" {
					endpoint = ArchURL
				}
			}
			if old := report.Sources[endpoint]; old.IsZero() || at.Before(old) {
				report.Sources[endpoint] = at
			}
		}
		report.Packages = append(report.Packages, row)
	}
	// Enrichment is meaningful only for advisory matches, never a package-name match.
	if report.Affected > 0 {
		endpoint := c.KEV
		if endpoint == "" {
			endpoint = KEVURL
		}
		entry, err := c.fetch(ctx, endpoint, nil)
		known := map[string]bool{}
		if err == nil {
			var feed struct {
				Version         string `json:"catalogVersion"`
				Vulnerabilities []struct {
					CVE string `json:"cveID"`
				}
			}
			err = json.Unmarshal(entry.Data, &feed)
			if err == nil && feed.Version == "" {
				err = fmt.Errorf("invalid KEV catalog")
			}
			if err == nil {
				for _, v := range feed.Vulnerabilities {
					known[v.CVE] = true
				}
				report.Sources[endpoint] = entry.Fetched
			}
		}
		if err != nil {
			report.Errors = append(report.Errors, "exploitation coverage: "+err.Error())
		} else {
			for i := range report.Packages {
				for j := range report.Packages[i].Findings {
					f := &report.Packages[i].Findings[j]
					yes := known[f.ID]
					for _, alias := range f.Aliases {
						yes = yes || known[alias]
					}
					f.Exploited = &yes
				}
			}
		}
		if c.ZeroDayURL != "" {
			entry, err := c.fetch(ctx, c.ZeroDayURL, nil)
			var feed struct {
				Version   int `json:"version"`
				Confirmed []struct {
					CVE    string `json:"cve"`
					Source string `json:"source"`
				} `json:"confirmed_zero_days"`
			}
			if err == nil {
				err = json.Unmarshal(entry.Data, &feed)
				if err == nil && feed.Version != 1 {
					err = fmt.Errorf("zero-day feed requires version 1")
				}
			}
			known := map[string]string{}
			if err == nil {
				for _, v := range feed.Confirmed {
					u, e := url.Parse(v.Source)
					if e != nil || u.Scheme != "https" || u.Host == "" || !strings.HasPrefix(v.CVE, "CVE-") {
						err = fmt.Errorf("invalid zero-day confirmation")
						break
					}
					known[v.CVE] = v.Source
				}
			}
			if err != nil {
				report.Errors = append(report.Errors, "zero-day coverage: "+err.Error())
			} else {
				report.Sources[c.ZeroDayURL] = entry.Fetched
				for i := range report.Packages {
					for j := range report.Packages[i].Findings {
						f := &report.Packages[i].Findings[j]
						source := known[f.ID]
						for _, alias := range f.Aliases {
							if known[alias] != "" {
								source = known[alias]
							}
						}
						if source != "" {
							yes := true
							f.ZeroDay = &yes
							f.ZeroDaySource = source
						}
					}
				}
			}
		}
	}
	if len(report.Errors) > 0 {
		return report, fmt.Errorf("security report incomplete: %d source errors", len(report.Errors))
	}
	return report, nil
}
