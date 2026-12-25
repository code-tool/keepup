package portfolio

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validCatalog = `
team: team-a
capacity_days: 59.4
objects:
  - name: mongo replicaset
    environment: prod
    source: package
    key: mongodb
    maintenances_per_year: 2
    hours_per_object: 0.5
    automation_factor: 1
  - name: ingress controller
    environment: non-prod
    source: helm
    key: ingress-nginx
    maintenances_per_year: 4
    hours_per_object: 0.25
    automation_factor: 1
  - name: sentry
    environment: prod
    source: static
    count: 1
    maintenances_per_year: 4
    hours_per_object: 12
    automation_factor: 1
`

const okObject = `  - name: redis sentinel
    environment: prod
    source: package
    key: redis
    maintenances_per_year: 2
    hours_per_object: 1
    automation_factor: 1
`

func catalogWith(objects string) string {
	return "team: team-a\nobjects:\n" + objects
}

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseValid(t *testing.T) {
	team, err := Parse([]byte(validCatalog), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if team.Team != "team-a" || team.HoursPerDay != 8 || len(team.Objects) != 3 {
		t.Fatalf("unexpected team: %+v", team)
	}
	if !almostEqual(team.CapacityHours(), 59.4*8) {
		t.Errorf("CapacityHours = %v, want %v", team.CapacityHours(), 59.4*8)
	}
	if got := team.Objects[0].AnnualHoursPerObject(); !almostEqual(got, 1) {
		t.Errorf("AnnualHoursPerObject = %v, want 1", got)
	}
	if c := team.Objects[2].Count; c == nil || *c != 1 {
		t.Errorf("static count = %v, want 1", c)
	}
}

func TestParseExplicitHoursPerDay(t *testing.T) {
	team, err := Parse([]byte("team: team-a\ncapacity_days: 10\nhours_per_day: 6\nobjects:\n"+okObject), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !almostEqual(team.CapacityHours(), 60) {
		t.Errorf("CapacityHours = %v, want 60", team.CapacityHours())
	}
}

func TestParseSameKeyDifferentEnvironments(t *testing.T) {
	nonProd := strings.Replace(okObject, "environment: prod", "environment: non-prod", 1)
	if _, err := Parse([]byte(catalogWith(okObject+nonProd)), nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseInvalid(t *testing.T) {
	static := strings.Replace(okObject, "source: package", "source: static", 1)
	with := func(from, to string) string { return catalogWith(strings.Replace(okObject, from, to, 1)) }

	cases := []struct {
		name, catalog, wantErr string
	}{
		{"empty", "", "empty catalog"},
		{"missing team", "objects:\n" + okObject, "team is required"},
		{"no objects", "team: team-a\n", "at least one object"},
		{"negative hours_per_day", "team: team-a\nhours_per_day: -1\nobjects:\n" + okObject, "hours_per_day must be > 0"},
		{"negative capacity", "team: team-a\ncapacity_days: -1\nobjects:\n" + okObject, "capacity_days must be >= 0"},
		{"unknown field", with("automation_factor: 1", "automation: 1"), "field automation not found"},
		{"bad environment", with("environment: prod", "environment: dev"), `environment "dev"`},
		{"bad source", with("source: package", "source: rpm"), `source "rpm"`},
		{"missing key", with("    key: redis\n", ""), "key is required"},
		{"count on package", catalogWith(okObject + "    count: 3\n"), "count is only allowed"},
		{"static without count", catalogWith(static), "count is required"},
		{"static negative count", catalogWith(static + "    count: -1\n"), "count must be >= 0"},
		{"zero hours", with("hours_per_object: 1", "hours_per_object: 0"), "hours_per_object must be > 0"},
		{"missing automation_factor", with("    automation_factor: 1\n", ""), "automation_factor must be > 0"},
		{"missing maintenances_per_year", with("    maintenances_per_year: 2\n", ""), "maintenances_per_year must be > 0"},
		{"duplicate key", catalogWith(okObject + okObject), "duplicates objects[0]"},
		{"duplicate static", catalogWith(static + "    count: 1\n" + static + "    count: 2\n"), "duplicates objects[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.catalog), nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "team-a.yaml"), validCatalog)
	writeFile(t, filepath.Join(dir, "bravo.yml"), strings.Replace(catalogWith(okObject), "team: team-a", "team: bravo", 1))
	writeFile(t, filepath.Join(dir, "README.txt"), "not a catalog")
	writeFile(t, filepath.Join(dir, ".hidden.yaml"), "garbage: [")

	p, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(p.Teams) != 2 || p.Teams[0].Team != "bravo" || p.Teams[1].Team != "team-a" {
		t.Fatalf("teams = %+v, want [bravo team-a]", p.Teams)
	}
}

func TestLoadDirConfigMapLayout(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "..2026_11_08_12_00_00.123", "team-a.yaml"), validCatalog)
	if err := os.Symlink("..2026_11_08_12_00_00.123", filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..data", "team-a.yaml"), filepath.Join(dir, "team-a.yaml")); err != nil {
		t.Fatal(err)
	}

	p, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(p.Teams) != 1 || p.Teams[0].Team != "team-a" {
		t.Fatalf("teams = %+v, want [team-a]", p.Teams)
	}
}

func TestLoadDirErrors(t *testing.T) {
	invalid := catalogWith(strings.Replace(okObject, "environment: prod", "environment: dev", 1))
	cases := []struct {
		name    string
		files   map[string]string
		wantErr string
	}{
		{"duplicate team", map[string]string{"a.yaml": validCatalog, "b.yaml": validCatalog}, `team "team-a" is already defined`},
		{"duplicate team in another case", map[string]string{"a.yaml": validCatalog, "b.yaml": strings.Replace(validCatalog, "team: team-a", "team: TEAM-A", 1)}, `team "team-a" is already defined`},
		{"invalid file", map[string]string{"team-a.yaml": invalid}, "team-a.yaml"},
		{"empty dir", nil, "no team catalogs"},
		{"invalid defaults", map[string]string{"defaults.yaml": "team: x\n", "team-a.yaml": validCatalog}, "field team not found"},
		{"two defaults", map[string]string{"defaults.yaml": defaultNorms, "defaults.yml": defaultNorms}, "defaults are already defined"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tc.files {
				writeFile(t, filepath.Join(dir, name), content)
			}
			_, err := LoadDir(dir)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadDirMissing(t *testing.T) {
	if _, err := LoadDir(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("expected error for missing directory")
	}
}

const defaultNorms = `
capacity_days: 100
hours_per_day: 6
objects:
  - name: redis
    source: package
    key: redis
    maintenances_per_year: 2
    hours_per_object: 1
    automation_factor: 1.5
  - environment: non-prod
    source: package
    key: redis
    hours_per_object: 0.5
  - name: ingress controller
    environment: prod
    source: helm
    key: ingress-nginx
    maintenances_per_year: 4
    hours_per_object: 0.25
    automation_factor: 1
`

func mustDefaults(t *testing.T) *Defaults {
	t.Helper()
	d, err := ParseDefaults([]byte(defaultNorms))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return d
}

func hoursByEnvironment(team Team, key string) map[string]float64 {
	res := make(map[string]float64)
	for _, o := range team.Objects {
		if o.Key == key {
			res[o.Environment] = o.AnnualHoursPerObject()
		}
	}
	return res
}

func TestParseDefaults(t *testing.T) {
	d := mustDefaults(t)
	if !almostEqual(d.CapacityHours(), 600) || len(d.Objects) != 3 {
		t.Fatalf("unexpected defaults: %+v", d)
	}
	for env, want := range map[string]float64{"prod": 3, "non-prod": 1.5} {
		o := d.Objects[Key{"package", "redis", env}]
		if o.Name != "redis" || !almostEqual(o.AnnualHoursPerObject(), want) {
			t.Errorf("%s = %+v, want %v hours", env, o, want)
		}
	}
	if _, ok := d.Objects[Key{"helm", "ingress-nginx", "non-prod"}]; ok {
		t.Error("prod norm must not apply to non-prod")
	}
}

func TestParseDefaultsInvalid(t *testing.T) {
	static := strings.Replace(okObject, "source: package", "source: static", 1) + "    count: 1\n"
	cases := []struct {
		name, catalog, wantErr string
	}{
		{"empty", "", "empty catalog"},
		{"static", "objects:\n" + static, "not allowed in defaults"},
		{"incomplete", "objects:\n  - {name: redis, source: package, key: redis}\n", "hours_per_object must be > 0"},
		{"duplicate", "objects:\n" + okObject + okObject, "duplicates objects[0]"},
		{"exclude", "exclude: []\n", "field exclude not found"},
		{"negative capacity", "capacity_days: -1\n", "capacity_days must be >= 0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseDefaults([]byte(tc.catalog))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseWithDefaults(t *testing.T) {
	cases := []struct {
		name, catalog, key string
		want               map[string]float64
	}{
		{"one field, both environments", `
objects:
  - {source: package, key: redis, maintenances_per_year: 4}
`, "redis", map[string]float64{"prod": 6, "non-prod": 3}},
		{"one environment", `
objects:
  - {source: package, key: redis, environment: prod, hours_per_object: 2}
`, "redis", map[string]float64{"prod": 6}},
		{"environment entry beats the common one", `
objects:
  - {source: package, key: redis, maintenances_per_year: 4, automation_factor: 1}
  - {source: package, key: redis, environment: prod, maintenances_per_year: 1}
`, "redis", map[string]float64{"prod": 1, "non-prod": 2}},
		{"own object", `
objects:
  - {name: php, source: package, key: php, maintenances_per_year: 1, hours_per_object: 1, automation_factor: 1}
`, "php", map[string]float64{"prod": 1, "non-prod": 1}},
		{"common entry, one environment excluded", `
objects:
  - {source: package, key: redis, maintenances_per_year: 4}
exclude:
  - {source: package, key: redis, environment: prod}
`, "redis", map[string]float64{"non-prod": 3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			team, err := Parse([]byte("team: team-a\n"+tc.catalog), mustDefaults(t))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			got := hoursByEnvironment(team, tc.key)
			if len(got) != len(tc.want) {
				t.Fatalf("hours = %v, want %v", got, tc.want)
			}
			for env, want := range tc.want {
				if !almostEqual(got[env], want) {
					t.Errorf("hours = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestParseCapacityWithDefaults(t *testing.T) {
	cases := []struct {
		catalog string
		want    float64
	}{
		{"team: team-a\n", 600},
		{"team: team-a\ncapacity_days: 10\n", 60},
		{"team: team-a\ncapacity_days: 0\n", 0},
		{"team: team-a\nhours_per_day: 8\n", 800},
	}
	for _, tc := range cases {
		team, err := Parse([]byte(tc.catalog), mustDefaults(t))
		if err != nil {
			t.Fatalf("%q: unexpected error: %v", tc.catalog, err)
		}
		if !almostEqual(team.CapacityHours(), tc.want) {
			t.Errorf("%q: CapacityHours = %v, want %v", tc.catalog, team.CapacityHours(), tc.want)
		}
	}
}

func TestParseExclude(t *testing.T) {
	team, err := Parse([]byte(`
team: team-a
objects:
  - {source: package, key: redis, environment: prod}
exclude:
  - {source: package, key: redis}
  - {source: helm, key: ingress-nginx, environment: prod, reason: counted elsewhere}
`), mustDefaults(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[Key]bool{
		{"package", "redis", "non-prod"}:  true,
		{"helm", "ingress-nginx", "prod"}: true,
	}
	if !maps.Equal(team.Excluded, want) {
		t.Errorf("Excluded = %v, want %v", team.Excluded, want)
	}
}

func TestParseWithDefaultsInvalid(t *testing.T) {
	cases := []struct {
		name, catalog, wantErr string
	}{
		{"incomplete norm without default", "objects:\n  - {name: php, source: package, key: php, hours_per_object: 1}\n", "maintenances_per_year must be > 0"},
		{"default covers one environment only", "objects:\n  - {source: helm, key: ingress-nginx, hours_per_object: 1}\n", "(ingress-nginx) non-prod: "},
		{"explicit zero", "objects:\n  - {source: package, key: redis, hours_per_object: 0}\n", "hours_per_object must be > 0"},
		{"static without environment", "objects:\n  - {name: x, source: static, count: 1, maintenances_per_year: 1, hours_per_object: 1, automation_factor: 1}\n", `environment ""`},
		{"in objects and exclude", "objects:\n  - {source: package, key: redis}\nexclude:\n  - {source: package, key: redis}\n", "also listed in objects"},
		{"exclude static", "exclude:\n  - {source: static, key: x}\n", `source "static"`},
		{"exclude without key", "exclude:\n  - {source: helm}\n", "key is required"},
		{"exclude bad environment", "exclude:\n  - {source: helm, key: x, environment: dev}\n", `environment "dev"`},
		{"exclude duplicate", "exclude:\n  - {source: helm, key: x}\n  - {source: helm, key: x}\n", "duplicate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte("team: team-a\n"+tc.catalog), mustDefaults(t))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadDirDefaults(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "defaults.yaml"), defaultNorms)
	p, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.Defaults == nil || len(p.Teams) != 0 {
		t.Fatalf("unexpected portfolio: %+v", p)
	}

	writeFile(t, filepath.Join(dir, "a-team.yaml"), "team: a-team\nobjects:\n  - {source: package, key: redis, maintenances_per_year: 4}\n")
	if p, err = LoadDir(dir); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(p.Teams) != 1 || len(p.Teams[0].Objects) != 2 {
		t.Fatalf("unexpected teams: %+v", p.Teams)
	}
}
