// Package update reads configured repositories and reports package versions.
//
// Threats: a repository URL that is not https, a redirect off https, an
// oversized catalog, and a malformed index. It does not download package
// archives or install them, and it does not disable TLS certificate checks.
package update

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/afterdarksys/adpm/internal/config"
	"github.com/afterdarksys/adpm/internal/repository"
)

const (
	maxIndexSize = 8 << 20
	maxPackages  = 10000
	maxNameLen   = 128
)

var packageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+:-]*$`)

// Report is one catalog entry compared with the local install ledger.
type Report struct {
	Repository string
	Name       string
	Version    string
	SHA256     string
	Installed  string
	Status     string
}

// NewClient is an HTTPS client with a 30 second timeout. roots replaces the
// system trust store when set. Certificate verification stays enabled.
func NewClient(roots *x509.CertPool) *http.Client {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS13}
	if roots != nil {
		tlsConfig.RootCAs = roots
	}
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: tlsConfig,
			Proxy:           http.ProxyFromEnvironment,
		},
		CheckRedirect: refuseInsecureRedirect,
	}
}

// DefaultClient uses the system certificate pool.
func DefaultClient() *http.Client {
	return NewClient(nil)
}

// Check reads every repository. A failure is returned with whatever reports
// were collected from the repositories that could be read.
func Check(ctx context.Context, repos []config.Repository, installed map[string]string, client *http.Client) ([]Report, error) {
	if client == nil {
		client = DefaultClient()
	}
	return check(ctx, repos, installed, func(repo config.Repository) ([]byte, error) { return readRepository(ctx, client, repo) })
}

// CheckAuthenticated shares the install catalog authentication and replay cache.
func CheckAuthenticated(ctx context.Context, repos []config.Repository, installed map[string]string, client repository.Client, denyLocal bool) ([]Report, error) {
	return check(ctx, repos, installed, func(repo config.Repository) ([]byte, error) {
		if repo.Path != "" {
			if denyLocal {
				return nil, fmt.Errorf("security policy denies local repositories")
			}
			return client.LocalCatalog(ctx, repo.Path)
		}
		return client.Catalog(ctx, repo.URL)
	})
}
func check(ctx context.Context, repos []config.Repository, installed map[string]string, read func(config.Repository) ([]byte, error)) ([]Report, error) {
	var reports []Report
	var failed []error
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return reports, err
		}
		body, err := read(repo)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", repo.Name, err))
			continue
		}
		entries, err := parseIndex(body)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", repo.Name, err))
			continue
		}
		for _, entry := range entries {
			current := installed[entry.Name]
			reports = append(reports, Report{
				Repository: repo.Name,
				Name:       entry.Name,
				Version:    entry.Version,
				SHA256:     entry.SHA256,
				Installed:  current,
				Status:     status(entry.Version, current),
			})
		}
	}
	if len(failed) == 0 {
		return reports, nil
	}
	return reports, joinErrors(failed)
}

func readRepository(ctx context.Context, client *http.Client, repo config.Repository) ([]byte, error) {
	if repo.Path != "" {
		return readLocal(repo.Path)
	}
	if repo.URL == "" {
		return nil, fmt.Errorf("repository has no url or path")
	}
	index, err := indexURL(repo.URL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, index, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "adpm")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("repository returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxIndexSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxIndexSize {
		return nil, fmt.Errorf("index exceeds %d bytes", maxIndexSize)
	}
	return body, nil
}

func indexURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", fmt.Errorf("repository URL must be https without credentials")
	}
	if !strings.HasSuffix(parsed.Path, "index.json") {
		parsed.Path = strings.TrimRight(parsed.Path, "/") + "/index.json"
	}
	return parsed.String(), nil
}

func readLocal(path string) ([]byte, error) {
	expanded, err := expandHome(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(expanded)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		expanded = filepath.Join(expanded, "index.json")
		info, err = os.Stat(expanded)
		if err != nil {
			return nil, err
		}
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", expanded)
	}
	if info.Size() > maxIndexSize {
		return nil, fmt.Errorf("index exceeds %d bytes", maxIndexSize)
	}
	file, err := os.Open(expanded)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, maxIndexSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxIndexSize {
		return nil, fmt.Errorf("index exceeds %d bytes", maxIndexSize)
	}
	return body, nil
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~/")), nil
	}
	return path, nil
}

type indexEntry struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

func parseIndex(body []byte) ([]indexEntry, error) {
	var doc struct {
		Packages []indexEntry `json:"packages"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("index: %w", err)
	}
	if len(doc.Packages) > maxPackages {
		return nil, fmt.Errorf("index exceeds %d packages", maxPackages)
	}
	for _, entry := range doc.Packages {
		if !packageName.MatchString(entry.Name) || len(entry.Name) > maxNameLen {
			return nil, fmt.Errorf("index has an invalid package name")
		}
		if entry.Version == "" || len(entry.Version) > maxNameLen || strings.ContainsAny(entry.Version, "\r\n") {
			return nil, fmt.Errorf("index has an invalid version for %s", entry.Name)
		}
		if entry.SHA256 != "" && !hexSHA256.MatchString(entry.SHA256) {
			return nil, fmt.Errorf("index has an invalid sha256 for %s", entry.Name)
		}
	}
	return doc.Packages, nil
}

var hexSHA256 = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func status(available, installed string) string {
	if installed == "" {
		return "not installed"
	}
	cmp, ok := compareVersions(available, installed)
	if !ok {
		if available == installed {
			return "current"
		}
		return "version differs"
	}
	switch {
	case cmp > 0:
		return "update available"
	case cmp < 0:
		return "installed is newer"
	default:
		return "current"
	}
}

func compareVersions(available, installed string) (int, bool) {
	left := strings.Split(available, ".")
	right := strings.Split(installed, ".")
	n := len(left)
	if len(right) > n {
		n = len(right)
	}
	for i := 0; i < n; i++ {
		lpart, rpart := "0", "0"
		if i < len(left) && left[i] != "" {
			lpart = left[i]
		}
		if i < len(right) && right[i] != "" {
			rpart = right[i]
		}
		lnum, lerr := strconv.Atoi(lpart)
		rnum, rerr := strconv.Atoi(rpart)
		if lerr != nil || rerr != nil || lnum < 0 || rnum < 0 {
			return 0, false
		}
		if lnum != rnum {
			if lnum < rnum {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

func refuseInsecureRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return fmt.Errorf("too many redirects")
	}
	if req.URL.User != nil {
		return fmt.Errorf("redirect with credentials refused")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("redirect to non-https refused")
	}
	return nil
}

func joinErrors(errs []error) error {
	parts := make([]string, len(errs))
	for i, err := range errs {
		parts[i] = err.Error()
	}
	return fmt.Errorf("%s", strings.Join(parts, "; "))
}
