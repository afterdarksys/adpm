package resolve

import (
	"fmt"
	"regexp"
	"strings"
)

// Versions are numeric dotted releases with optional SemVer prerelease/build
// suffixes. Release components are compared numerically without integer overflow.
var versionRE = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
var clauseRE = regexp.MustCompile(`^(>=|<=|!=|==|=|>|<)?\s*([^\s,]+)$`)

func ValidVersion(v string) bool { return versionRE.MatchString(v) }
func number(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return strings.Compare(a, b)
}
func numeric(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}
func Compare(a, b string) int {
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	ar, ap, ah := strings.Cut(a, "-")
	br, bp, bh := strings.Cut(b, "-")
	aa, bb := strings.Split(ar, "."), strings.Split(br, ".")
	for i := 0; i < len(aa) || i < len(bb); i++ {
		x, y := "0", "0"
		if i < len(aa) {
			x = aa[i]
		}
		if i < len(bb) {
			y = bb[i]
		}
		if c := number(x, y); c != 0 {
			return c
		}
	}
	if !ah && !bh {
		return 0
	}
	if !ah {
		return 1
	}
	if !bh {
		return -1
	}
	aa, bb = strings.Split(ap, "."), strings.Split(bp, ".")
	for i := 0; i < len(aa) && i < len(bb); i++ {
		x, y := aa[i], bb[i]
		var c int
		if numeric(x) && numeric(y) {
			c = number(x, y)
		} else if numeric(x) {
			c = -1
		} else if numeric(y) {
			c = 1
		} else {
			c = strings.Compare(x, y)
		}
		if c != 0 {
			return c
		}
	}
	if len(aa) < len(bb) {
		return -1
	}
	if len(aa) > len(bb) {
		return 1
	}
	return 0
}

// Commas mean AND, || means OR. Unsupported syntax is rejected, never treated
// as a literal version. latest is retained as a legacy unconstrained alias.
func Match(version, constraint string) (bool, error) {
	if !ValidVersion(version) {
		return false, fmt.Errorf("invalid version %q", version)
	}
	constraint = strings.TrimSpace(constraint)
	if constraint == "" || constraint == "*" || constraint == "latest" {
		return true, nil
	}
	result := false
	for _, alternative := range strings.Split(constraint, "||") {
		ok := true
		for _, clause := range strings.Split(alternative, ",") {
			m := clauseRE.FindStringSubmatch(strings.TrimSpace(clause))
			if m == nil || !ValidVersion(m[2]) {
				return false, fmt.Errorf("invalid version constraint %q", constraint)
			}
			c := Compare(version, m[2])
			hit := false
			switch m[1] {
			case "", "=", "==":
				hit = c == 0
			case "!=":
				hit = c != 0
			case ">":
				hit = c > 0
			case ">=":
				hit = c >= 0
			case "<":
				hit = c < 0
			case "<=":
				hit = c <= 0
			}
			ok = ok && hit
		}
		result = result || ok
	}
	return result, nil
}
