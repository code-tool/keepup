package packagenames

import "testing"

func TestParse_EmptyUsesDefault(t *testing.T) {
	m, err := Parse("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := m["debian"]; got.EOL.Package != "debian" || got.CVE.Package != "debian_linux" {
		t.Errorf("unexpected default entry for debian: %+v", got)
	}
}

func TestParse_OverrideReplacesDefault(t *testing.T) {
	m, err := Parse(`{"proxysql": {"cve": {"package": "proxysql"}}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(m) != 1 || m["proxysql"].CVE.Package != "proxysql" || m["proxysql"].EOL.Package != "" {
		t.Errorf("unexpected map: %+v", m)
	}
}

func TestParse_InvalidJSON(t *testing.T) {
	if _, err := Parse("{"); err == nil {
		t.Fatal("expected an error")
	}
}
