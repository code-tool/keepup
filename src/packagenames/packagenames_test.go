package packagenames

import (
	"slices"
	"testing"
)

func TestParse_EmptyUsesDefault(t *testing.T) {
	m, err := Parse("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := m["redis"]; got.EOL.Package != "redis" || !slices.Equal(got.CVE, []string{"redis:redis"}) {
		t.Errorf("unexpected default entry for redis: %+v", got)
	}
}

func TestParse_OverrideReplacesDefault(t *testing.T) {
	m, err := Parse(`{"proxysql": {"cve": ["proxysql:proxysql"]}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m) != 1 || len(m["proxysql"].CVE) != 1 || m["proxysql"].EOL.Package != "" {
		t.Errorf("unexpected map: %+v", m)
	}
}

func TestParse_Invalid(t *testing.T) {
	for _, raw := range []string{
		`{`,
		`{"redis": {"cve": ["redis"]}}`,
		`{"redis": {"cve": {"package": "redis"}}}`,
	} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("expected an error for %s", raw)
		}
	}
}
