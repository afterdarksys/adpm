// Package repository fetches authenticated catalogs and content-addressed archives.
// Remote catalogs must have an expiring Ed25519 signature from the caller's trust
// store. Offline reads recheck signatures, expiry, and archive hashes. This is not
// a TUF implementation. Versioned catalogs have per-cache replay protection.
package repository

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/afterdarksys/adpm/internal/permissions"
	"github.com/afterdarksys/adpm/internal/sign"
)

const (
	MaxCatalog   = 8 << 20
	maxSignature = 16 << 10
	maxArchive   = 2 << 30
)

type Client struct {
	CacheDir       string
	TrustDirs      []string
	Offline        bool
	KeyScopes      map[string][]string
	RequireVersion bool
	// HTTP supplies a transport for tests or private CA deployments. Redirect
	// policy and a finite timeout are enforced even with a supplied client.
	HTTP *http.Client
}

var transport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
}

func IsRemote(raw string) bool { return strings.Contains(raw, "://") }

func checkedURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(u.Path, "\\") {
		return nil, fmt.Errorf("repository URL must be HTTPS without credentials, query, or fragment")
	}
	return u, nil
}

// IndexURL accepts an HTTPS repository directory or its index.json URL.
func IndexURL(raw string) (string, error) {
	u, err := checkedURL(raw)
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(u.Path, "/index.json") {
		u.Path = strings.TrimRight(u.Path, "/") + "/index.json"
		u.RawPath = ""
	}
	return u.String(), nil
}

// ArtifactURL confines catalog paths to the repository's directory and origin.
// Paths are literal unescaped relative paths, never URLs or traversal segments.
func ArtifactURL(index, name string) (string, error) {
	u, err := checkedURL(index)
	if err != nil {
		return "", err
	}
	if name == "" || strings.ContainsAny(name, "\\%?#:\x00\r\n") || strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("invalid repository artifact path %q", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("repository artifact path escapes or is not canonical")
		}
	}
	u.Path = u.Path[:strings.LastIndex(u.Path, "/")+1] + name
	u.RawPath = ""
	return u.String(), nil
}

func (c Client) initCache() error {
	if c.CacheDir == "" {
		return fmt.Errorf("repository cache directory is required")
	}
	if err := os.MkdirAll(c.CacheDir, 0700); err != nil {
		return err
	}
	return permissions.TrustedTree(c.CacheDir)
}

func (c Client) get(ctx context.Context, raw string, dst io.Writer, limit int64) error {
	u, err := checkedURL(raw)
	if err != nil {
		return err
	}
	if c.Offline {
		return fmt.Errorf("offline: network access refused")
	}
	client := http.Client{Timeout: 5 * time.Minute, Transport: transport}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	if client.Timeout <= 0 || client.Timeout > 5*time.Minute {
		client.Timeout = 5 * time.Minute
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		v, err := checkedURL(req.URL.String())
		if err != nil {
			return err
		}
		if len(via) >= 3 || v.Host != u.Host {
			return fmt.Errorf("repository redirect outside origin or redirect limit exceeded")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "adpm")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch %s: HTTP %d", raw, resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return fmt.Errorf("download exceeds %d bytes", limit)
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("download exceeds %d bytes", limit)
	}
	return nil
}

func (c Client) download(ctx context.Context, raw string, limit int64) ([]byte, error) {
	var b strings.Builder
	if err := c.get(ctx, raw, &b, limit); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

type cachedCatalog struct {
	Catalog   []byte `json:"catalog"`
	Signature []byte `json:"signature"`
}

// Catalog always refreshes online. Failure never falls back to stale cache.
// The signed byte pair is cached atomically only after successful validation.
func (c Client) Catalog(ctx context.Context, raw string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	index, err := IndexURL(raw)
	if err != nil {
		return nil, err
	}
	if err := c.initCache(); err != nil {
		return nil, err
	}
	var allowed []string
	if c.KeyScopes != nil {
		for source, keys := range c.KeyScopes {
			canonical, e := IndexURL(source)
			if e != nil {
				return nil, e
			}
			if canonical == index {
				allowed = append(allowed, keys...)
			}
		}
		if len(allowed) == 0 {
			return nil, fmt.Errorf("repository is not allowed by security policy: %s", index)
		}
	}
	key := sha256.Sum256([]byte(index))
	lock, err := os.OpenFile(filepath.Join(c.CacheDir, fmt.Sprintf(".catalog-%x.lock", key)), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("catalog refresh already active: %w", err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	path := filepath.Join(c.CacheDir, fmt.Sprintf("catalog-%x.json", key))
	var pair cachedCatalog
	if c.Offline {
		data, err := readLimited(path, 12<<20)
		if err != nil {
			return nil, fmt.Errorf("offline catalog unavailable: %w", err)
		}
		if err := json.Unmarshal(data, &pair); err != nil {
			return nil, err
		}
	} else {
		pair.Catalog, err = c.download(ctx, index, MaxCatalog)
		if err != nil {
			return nil, err
		}
		pair.Signature, err = c.download(ctx, index+sign.SigSuffix, maxSignature)
		if err != nil {
			return nil, err
		}
	}
	if len(pair.Catalog) > MaxCatalog || len(pair.Signature) > maxSignature {
		return nil, fmt.Errorf("cached catalog exceeds size limit")
	}
	if !json.Valid(pair.Catalog) {
		return nil, fmt.Errorf("invalid catalog JSON")
	}
	var signature struct {
		Expires string `json:"expires"`
	}
	if err := json.Unmarshal(pair.Signature, &signature); err != nil {
		return nil, err
	}
	if signature.Expires == "" {
		return nil, fmt.Errorf("remote catalog signature must have an expiry")
	}
	stage, err := os.MkdirTemp(c.CacheDir, ".verify-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	file := filepath.Join(stage, "index.json")
	if err := os.WriteFile(file, pair.Catalog, 0600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(file+sign.SigSuffix, pair.Signature, 0600); err != nil {
		return nil, err
	}
	result, err := sign.Verify(file, "", c.TrustDirs, time.Now())
	if err != nil {
		return nil, fmt.Errorf("catalog authentication: %w", err)
	}
	if allowed != nil {
		matched := false
		for _, id := range allowed {
			if strings.EqualFold(id, result.KeyID) {
				matched = true
			}
		}
		if !matched {
			return nil, fmt.Errorf("catalog signer is not authorized for %s", index)
		}
	}
	if err := c.checkVersion(path+".version", pair.Catalog); err != nil {
		return nil, err
	}
	if !c.Offline {
		data, err := json.Marshal(pair)
		if err != nil {
			return nil, err
		}
		if err := atomicWrite(path, data); err != nil {
			return nil, err
		}
	}
	return pair.Catalog, nil
}

func validDigest(digest string) bool {
	b, err := hex.DecodeString(digest)
	return err == nil && len(b) == sha256.Size
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxArchive {
		return "", fmt.Errorf("invalid cached archive")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxArchive+1))
	if err != nil {
		return "", err
	}
	if n > maxArchive {
		return "", fmt.Errorf("archive exceeds size limit")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Artifact rehashes cached content on every use. Incomplete or corrupt downloads
// never become cache entries. Corrupt cached bytes are errors, including online.
func (c Client) Artifact(ctx context.Context, raw, digest string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := checkedURL(raw); err != nil {
		return "", err
	}
	if !validDigest(digest) {
		return "", fmt.Errorf("invalid artifact SHA-256")
	}
	digest = strings.ToLower(digest)
	if err := c.initCache(); err != nil {
		return "", err
	}
	path := filepath.Join(c.CacheDir, digest+".adpm")
	if sum, err := hashFile(path); err == nil {
		if sum != digest {
			return "", fmt.Errorf("cached archive checksum mismatch: %s", path)
		}
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if c.Offline {
		return "", fmt.Errorf("offline artifact unavailable: %s", digest)
	}
	f, err := os.CreateTemp(c.CacheDir, ".download-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	err = c.get(ctx, raw, io.MultiWriter(f, h), maxArchive)
	if err == nil && hex.EncodeToString(h.Sum(nil)) != digest {
		err = fmt.Errorf("download checksum mismatch")
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

// VerifyArtifact adds an optional per-package Ed25519 signature check. The
// authenticated catalog hash already authenticates content without this option.
func (c Client) VerifyArtifact(ctx context.Context, raw, archive string) error {
	path := archive + sign.SigSuffix
	var data []byte
	var err error
	if c.Offline {
		data, err = readLimited(path, maxSignature)
	} else {
		data, err = c.download(ctx, raw+sign.SigSuffix, maxSignature)
	}
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(c.CacheDir, ".signature-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if _, err := sign.Verify(archive, f.Name(), c.TrustDirs, time.Now()); err != nil {
		return err
	}
	if !c.Offline {
		return atomicWrite(path, data)
	}
	return nil
}

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid or oversized cache entry")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("cache entry exceeds size limit")
	}
	return data, nil
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".cache-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// Persist the high-water mark separately from the replaceable catalog pair.
// Callers must hold the per-catalog lock across checking and writing.
func (c Client) checkVersion(path string, data []byte) error {
	var catalog struct {
		Version uint64 `json:"version"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		return err
	}
	if c.RequireVersion && catalog.Version == 0 {
		return fmt.Errorf("security policy requires a positive catalog version")
	}
	type mark struct {
		Version uint64 `json:"version"`
		Digest  string `json:"digest"`
	}
	var previous mark
	old, err := readLimited(path, 1024)
	if err == nil {
		if err := json.Unmarshal(old, &previous); err != nil {
			return fmt.Errorf("invalid catalog replay state: %w", err)
		}
		if previous.Version == 0 || !validDigest(previous.Digest) {
			return fmt.Errorf("invalid catalog replay state")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if catalog.Version < previous.Version {
		return fmt.Errorf("catalog replay rejected: version %d is older than %d", catalog.Version, previous.Version)
	}
	if catalog.Version == previous.Version && previous.Version > 0 && digest != previous.Digest {
		return fmt.Errorf("catalog version reused with different contents")
	}
	if catalog.Version > previous.Version {
		encoded, _ := json.Marshal(mark{catalog.Version, digest})
		return atomicWrite(path, encoded)
	}
	return nil
}
