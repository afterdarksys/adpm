package config

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

const maxRepositories = 64

// Repository is one place adpm update looks for an index.json catalog.
// URL is https. Path is a directory or an index file.
type Repository struct {
	Name string
	URL  string
	Path string
}

// Repositories reads the repositories list. An absent list is empty.
// Each entry needs a name and exactly one of url or path. A url must be
// https and must not carry credentials.
func Repositories(doc map[string]interface{}) ([]Repository, error) {
	if doc == nil {
		return nil, nil
	}
	raw, ok := doc["repositories"]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]interface{})
	if !ok {
		return nil, fmt.Errorf("repositories must be a list")
	}
	if len(items) > maxRepositories {
		return nil, fmt.Errorf("repositories exceeds %d entries", maxRepositories)
	}
	repos := make([]Repository, 0, len(items))
	seen := map[string]bool{}
	for _, item := range items {
		fields, ok := item.(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("repository entries must be mappings")
		}
		repo, err := repository(fields)
		if err != nil {
			return nil, err
		}
		if seen[repo.Name] {
			return nil, fmt.Errorf("duplicate repository %s", repo.Name)
		}
		seen[repo.Name] = true
		repos = append(repos, repo)
	}
	return repos, nil
}

func repository(fields map[string]interface{}) (Repository, error) {
	name, err := scalar(fields, "name")
	if err != nil {
		return Repository{}, err
	}
	if !repoName.MatchString(name) {
		return Repository{}, fmt.Errorf("invalid repository name %q", name)
	}
	rawURL, err := scalar(fields, "url")
	if err != nil {
		return Repository{}, err
	}
	path, err := scalar(fields, "path")
	if err != nil {
		return Repository{}, err
	}
	if (rawURL == "") == (path == "") {
		return Repository{}, fmt.Errorf("repository %s needs exactly one of url or path", name)
	}
	if rawURL != "" {
		if err := validateRepoURL(rawURL); err != nil {
			return Repository{}, fmt.Errorf("repository %s: %w", name, err)
		}
	}
	if path != "" {
		if len(path) > 4096 || strings.Contains(path, "\x00") {
			return Repository{}, fmt.Errorf("repository %s has an invalid path", name)
		}
		if path != "~" && !strings.HasPrefix(path, "~/") && !filepath.IsAbs(path) {
			return Repository{}, fmt.Errorf("repository %s path must be absolute", name)
		}
	}
	return Repository{Name: name, URL: rawURL, Path: path}, nil
}

func scalar(fields map[string]interface{}, key string) (string, error) {
	value, ok := fields[key]
	if !ok || value == nil {
		return "", nil
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("repository %s must be a string", key)
	}
	return strings.TrimSpace(text), nil
}

func validateRepoURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || len(raw) > 2048 {
		return fmt.Errorf("url must be https without credentials")
	}
	return nil
}
