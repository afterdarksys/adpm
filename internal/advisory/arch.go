package advisory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const ArchURL = "https://security.archlinux.org/issues/all.json"

func compareArch(a, b string) (int, error) {
	out, err := exec.Command("vercmp", a, b).Output()
	if err != nil {
		return 0, fmt.Errorf("Arch comparisons require native vercmp: %w", err)
	}
	value, err := strconv.Atoi(strings.TrimSpace(string(out)))
	return value, err
}
func (c Client) queryArch(ctx context.Context, id Identity) ([]Finding, time.Time, error) {
	endpoint := c.Arch
	if endpoint == "" {
		endpoint = ArchURL
	}
	entry, err := c.fetch(ctx, endpoint, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(bytes.TrimSpace(entry.Data)) == 0 || bytes.TrimSpace(entry.Data)[0] != '[' {
		return nil, entry.Fetched, fmt.Errorf("invalid Arch advisory feed")
	}
	var groups []struct {
		Name     string   `json:"name"`
		Packages []string `json:"packages"`
		Affected string   `json:"affected"`
		Fixed    string   `json:"fixed"`
		Issues   []string `json:"issues"`
		Severity string   `json:"severity"`
	}
	if err := json.Unmarshal(entry.Data, &groups); err != nil {
		return nil, entry.Fetched, err
	}
	compare := c.CompareArch
	if compare == nil {
		compare = compareArch
	}
	var findings []Finding
	uncertain := false
	for _, g := range groups {
		matched := false
		for _, name := range g.Packages {
			if name == id.Name {
				matched = true
			}
		}
		if !matched {
			continue
		}
		if g.Name == "" || g.Affected == "" {
			uncertain = true
			continue
		}
		if id.Version != g.Affected {
			if g.Fixed == "" {
				uncertain = true
				continue
			}
			fixed, err := compare(id.Version, g.Fixed)
			if err != nil {
				return findings, entry.Fetched, err
			}
			if fixed >= 0 {
				continue
			}
			affected, err := compare(id.Version, g.Affected)
			if err != nil {
				return findings, entry.Fetched, err
			}
			if affected < 0 {
				uncertain = true
				continue
			}
		}
		findings = append(findings, Finding{ID: g.Name, Aliases: g.Issues, Summary: "Arch Linux advisory (" + g.Severity + ")", URL: "https://security.archlinux.org/" + g.Name})
	}
	if uncertain {
		return findings, entry.Fetched, fmt.Errorf("Arch feed does not establish a complete affected range for this installed version")
	}
	return findings, entry.Fetched, nil
}
