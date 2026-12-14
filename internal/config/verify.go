package config

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	catalogrepo "github.com/afterdarksys/adpm/internal/repository"
	"gopkg.in/yaml.v3"
)

type Logging struct {
	Enabled *bool  `yaml:"enabled"`
	File    string `yaml:"file"`
	Level   string `yaml:"level"`
}

func LoggingSettings(doc map[string]interface{}) (Logging, error) {
	settings := Logging{Level: "info"}
	if value, ok := doc["logging"]; ok {
		if _, ok := value.(map[string]interface{}); !ok {
			return settings, fmt.Errorf("logging must be a mapping")
		}
		data, err := yaml.Marshal(value)
		if err != nil {
			return settings, err
		}
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		if err := decoder.Decode(&settings); err != nil {
			return settings, fmt.Errorf("logging configuration: %w", err)
		}
	}
	if settings.Level != "info" && settings.Level != "error" {
		return settings, fmt.Errorf("logging.level must be info or error")
	}
	if settings.Enabled != nil && *settings.Enabled && settings.File == "" {
		return settings, fmt.Errorf("logging.file is required when logging is enabled")
	}
	if settings.File != "" {
		if err := configuredPath(settings.File, "logging.file"); err != nil {
			return settings, err
		}
	}
	return settings, nil
}

func configuredPath(path, label string) error {
	if strings.ContainsAny(path, "\x00\r\n") || (!filepath.IsAbs(path) && path != "~" && !strings.HasPrefix(path, "~/")) {
		return fmt.Errorf("%s must be an absolute path or ~/ path", label)
	}
	return nil
}

// Verify validates stored values without touching referenced paths or networking.
// Unknown top-level extension keys remain compatible with the configuration loader.
func Verify(doc map[string]interface{}) error {
	for _, key := range []string{"database", "prefix", "trusted_keys", "trusted_key_dir"} {
		if value, ok := doc[key]; ok {
			path, ok := value.(string)
			if !ok || path == "" {
				return fmt.Errorf("%s must be a nonempty path string", key)
			}
			if err := configuredPath(path, key); err != nil {
				return err
			}
		}
	}
	repos, err := Repositories(doc)
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if repo.URL != "" {
			if _, err := catalogrepo.IndexURL(repo.URL); err != nil {
				return fmt.Errorf("repository %s: %w", repo.Name, err)
			}
		}
	}
	if _, err := LoggingSettings(doc); err != nil {
		return err
	}
	if value, ok := doc["defaults"]; ok {
		defaults, ok := value.(map[string]interface{})
		if !ok {
			return fmt.Errorf("defaults must be a mapping")
		}
		for command, value := range defaults {
			if _, ok := value.(map[string]interface{}); !ok {
				return fmt.Errorf("defaults.%s must be a mapping", command)
			}
		}
	}
	if value, ok := doc["distribution"]; ok {
		if _, ok := value.(map[string]interface{}); !ok {
			return fmt.Errorf("distribution must be a mapping")
		}
		data, err := yaml.Marshal(value)
		if err != nil {
			return err
		}
		var d Distribution
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		if err := decoder.Decode(&d); err != nil {
			return fmt.Errorf("distribution: %w", err)
		}
		if d.OS == "" || d.ID == "" || d.Family == "" {
			return fmt.Errorf("distribution identity is incomplete")
		}
	}
	return nil
}
