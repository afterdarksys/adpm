package resolve

import (
	"strings"
	"testing"
)

func dep(name, c string) Requirement { return Requirement{Name: name, Constraint: c} }
func pkg(name, v string, deps ...Requirement) Package {
	return Package{Name: name, Version: v, Dependencies: deps}
}
func TestVersions(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{{"1.10", "1.9", 1}, {"1.0", "1.0.0", 0}, {"2.0-rc.1", "2.0", -1}, {"1.0+build", "1.0", 0}, {"1.0-alpha.2", "1.0-alpha.10", -1}, {"999999999999999999999999", "2", 1}} {
		if got := Compare(tc.a, tc.b); got != tc.want {
			t.Errorf("Compare(%s,%s)=%d", tc.a, tc.b, got)
		}
	}
	for _, tc := range []struct {
		v, c string
		want bool
	}{{"2.5", ">=2, <3", true}, {"3", ">=2, <3", false}, {"1", "=1 || >=3", true}, {"2", "!=2", false}} {
		got, err := Match(tc.v, tc.c)
		if err != nil || got != tc.want {
			t.Errorf("Match(%s,%s)=%v,%v", tc.v, tc.c, got, err)
		}
	}
	for _, bad := range []string{"^1.0", ">=1 <3", ">=1,", "1 ||", "banana"} {
		if _, err := Match("1", bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
func TestBacktrackingDiamond(t *testing.T) {
	pool := []Package{pkg("app", "1", dep("a", "*"), dep("b", "*")), pkg("a", "2", dep("shared", ">=2")), pkg("a", "1", dep("shared", "<2")), pkg("b", "1", dep("shared", "<2")), pkg("shared", "2"), pkg("shared", "1")}
	plan, err := Solve(pool, []Requirement{dep("app", "*")})
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(plan); err != nil {
		t.Fatal(err)
	}
	for _, p := range plan {
		if p.Name == "a" && p.Version != "1" {
			t.Fatalf("did not backtrack: %v", plan)
		}
	}
	if plan[len(plan)-1].Name != "app" {
		t.Fatalf("order: %v", plan)
	}
}
func TestInstalledDependentsAndProviders(t *testing.T) {
	app := pkg("app", "1", dep("lib", "<2"))
	app.Installed = true
	lib := pkg("lib", "1")
	lib.Installed = true
	if _, err := Solve([]Package{app, lib, pkg("lib", "2")}, []Requirement{dep("lib", ">=2")}); err == nil {
		t.Fatal("broke installed app")
	}
	provider := pkg("musl", "1.2")
	provider.Provides = map[string]string{"libc": "1"}
	plan, err := Solve([]Package{provider, pkg("shell", "1", dep("libc", ">=1"))}, []Requirement{dep("shell", "*")})
	if err != nil || len(plan) != 2 {
		t.Fatalf("%v %v", plan, err)
	}
	provider.Conflicts = []Requirement{dep("shell", "*")}
	if _, err := Solve([]Package{provider, pkg("shell", "1", dep("libc", "*"))}, []Requirement{dep("shell", "*")}); err == nil {
		t.Fatal("ignored conflict")
	}
}
func TestCycleAndMissing(t *testing.T) {
	_, err := Solve([]Package{pkg("a", "1", dep("b", "*")), pkg("b", "1", dep("a", "*"))}, []Requirement{dep("a", "*")})
	if err != nil {
		t.Fatalf("%v", err)
	}
	_, err = Solve([]Package{pkg("a", "1", Requirement{Name: "absent", Constraint: ">=2", From: "a@1"})}, []Requirement{dep("a", "*")})
	if err == nil || !strings.Contains(err.Error(), "a@1 requires absent >=2") {
		t.Fatalf("%v", err)
	}
}
func TestMalformedMetadata(t *testing.T) {
	for _, value := range []any{[]any{"x"}, map[string]any{"x": 42}, map[string]any{"x": map[string]any{"type": "mystery"}}} {
		_, err := FromMetadata(map[string]any{"name": "app", "version": "1", "dependencies": value})
		if err == nil {
			t.Fatalf("accepted %v", value)
		}
	}
}

func TestPrefersNewestRuntimeCycle(t *testing.T) {
	plan, err := Solve([]Package{pkg("a", "2", dep("b", "*")), pkg("a", "1"), pkg("b", "1", dep("a", "*"))}, []Requirement{dep("a", "*")})
	if err != nil || len(plan) != 2 || plan[len(plan)-1].Version != "2" {
		t.Fatalf("%v %v", plan, err)
	}
}

func TestReplacementIsVersionScopedAndPreservesDependents(t *testing.T) {
	old := pkg("old", "1")
	old.Installed = true
	replacement := pkg("new", "1")
	replacement.Replaces = []Requirement{dep("old", "<2")}
	plan, err := Solve([]Package{old, replacement}, []Requirement{dep("new", "*")})
	if err != nil || len(plan) != 1 || plan[0].Name != "new" {
		t.Fatalf("%v %v", plan, err)
	}
	app := pkg("app", "1", dep("old", "*"))
	app.Installed = true
	if _, err := Solve([]Package{old, app, replacement}, []Requirement{dep("new", "*")}); err == nil {
		t.Fatal("replacement broke dependent")
	}
	replacement.Provides = map[string]string{"old": "1"}
	if plan, err := Solve([]Package{old, app, replacement}, []Requirement{dep("new", "*")}); err != nil || len(plan) != 2 {
		t.Fatalf("%v %v", plan, err)
	}
	old.Version = "2"
	plan, err = Solve([]Package{old, replacement}, []Requirement{dep("new", "*")})
	if err != nil || len(plan) != 2 {
		t.Fatalf("version scope ignored: %v %v", plan, err)
	}
}
