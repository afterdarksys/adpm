// Package archpkg parses ALPM metadata without executing package scripts.
package archpkg

import (
	"bufio"
	"fmt"
	"path"
	"regexp"
	"strings"
)

type Metadata struct {
	Fields        map[string][]string `json:"fields"`
	InstallScript string              `json:"install_script,omitempty"`
	BuildInfo     string              `json:"original_buildinfo,omitempty"`
}

var NamePattern = regexp.MustCompile(`^[a-z0-9@_+][a-z0-9@._+\-]*$`)
var ArchPattern = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
var VersionPattern = regexp.MustCompile(`^([0-9]+:)?[^\s/:\x00-\x1f]+-[0-9]+(\.[0-9]+)*$`)

func Parse(data []byte) (*Metadata, error) {
	m := &Metadata{Fields: map[string][]string{}}
	s := bufio.NewScanner(strings.NewReader(string(data)))
	s.Buffer(make([]byte, 4096), 1<<20)
	repeat := map[string]bool{"license": true, "replaces": true, "group": true, "conflict": true, "provides": true, "backup": true, "depend": true, "optdepend": true, "makedepend": true, "checkdepend": true, "xdata": true}
	for s.Scan() {
		line := strings.TrimLeft(s.Text(), " \t")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, " = ")
		if !ok || key == "" || strings.ContainsAny(key, " \t\r\x00") || strings.ContainsAny(value, "\r\x00") {
			return nil, fmt.Errorf("invalid .PKGINFO line")
		}
		if !repeat[key] && len(m.Fields[key]) > 0 {
			return nil, fmt.Errorf("duplicate .PKGINFO field %s", key)
		}
		m.Fields[key] = append(m.Fields[key], value)
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if !NamePattern.MatchString(m.One("pkgname")) || !VersionPattern.MatchString(m.One("pkgver")) || !ArchPattern.MatchString(m.One("arch")) {
		return nil, fmt.Errorf(".PKGINFO requires valid pkgname, full pkgver (including pkgrel), and arch")
	}
	for _, p := range m.Fields["backup"] {
		if !SafePath(p) {
			return nil, fmt.Errorf("invalid Arch backup path %q", p)
		}
	}
	return m, nil
}

func (m *Metadata) One(key string) string {
	if m != nil && len(m.Fields[key]) > 0 {
		return m.Fields[key][0]
	}
	return ""
}

func SafePath(p string) bool {
	return p != "" && p != "." && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../") && !strings.ContainsAny(p, "\t\r\n\x00")
}

// Sections reads the local pacman database's desc/files records.
func Sections(data []byte) (map[string][]string, error) {
	m := map[string][]string{}
	key := ""
	s := bufio.NewScanner(strings.NewReader(string(data)))
	s.Buffer(make([]byte, 4096), 1<<20)
	for s.Scan() {
		line := s.Text()
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "%") && strings.HasSuffix(line, "%") {
			key = strings.Trim(line, "%")
			if _, exists := m[key]; exists || key == "" {
				return nil, fmt.Errorf("duplicate or empty pacman database section")
			}
			m[key] = []string{}
		} else {
			if key == "" || strings.ContainsAny(line, "\r\x00") {
				return nil, fmt.Errorf("invalid pacman database record")
			}
			m[key] = append(m[key], line)
		}
	}
	return m, s.Err()
}
