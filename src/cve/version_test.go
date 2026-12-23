package cve

import "testing"

func TestUpstreamVersion(t *testing.T) {
	for raw, want := range map[string]string{
		"6:7.4.7-1rl1~bookworm1": "7.4.7",
		"1:8.4.5-5-1.bookworm":   "8.4.5-5",
		"4.0.6-1":                "4.0.6",
		"8.3.17":                 "8.3.17",
		"1.6.18+dfsg-1":          "1.6.18",
		"unknown":                "",
		"":                       "",
	} {
		if got := upstreamVersion(raw); got != want {
			t.Errorf("upstreamVersion(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestCPEMatchAffects(t *testing.T) {
	const anyVersion = "cpe:2.3:a:v:p:*:*:*:*:*:*:*:*"
	tests := []struct {
		name    string
		version string
		match   cpeMatch
		want    bool
	}{
		{"below end", "7.4.5", cpeMatch{Criteria: anyVersion, VersionEndExcluding: "7.4.6"}, true},
		{"end excluded", "7.4.6", cpeMatch{Criteria: anyVersion, VersionEndExcluding: "7.4.6"}, false},
		{"end included", "7.4.6", cpeMatch{Criteria: anyVersion, VersionEndIncluding: "7.4.6"}, true},
		{"start included", "7.4.0", cpeMatch{Criteria: anyVersion, VersionStartIncluding: "7.4"}, true},
		{"start excluded", "7.4.0", cpeMatch{Criteria: anyVersion, VersionStartExcluding: "7.4.0"}, false},
		{"numeric order", "7.4.10", cpeMatch{Criteria: anyVersion, VersionEndExcluding: "7.4.9"}, false},
		{"year-based version", "2025.8.1", cpeMatch{Criteria: anyVersion, VersionEndExcluding: "2025.8.3"}, true},
		{"date bound", "8.4.5-5", cpeMatch{Criteria: anyVersion, VersionEndIncluding: "2021-03-03"}, false},
		{"rebuild of the end version", "8.4.5-5", cpeMatch{Criteria: anyVersion, VersionEndIncluding: "8.4.5"}, true},
		{"rebuild before fixed rebuild", "8.0.32-23", cpeMatch{Criteria: anyVersion, VersionEndExcluding: "8.0.32-24"}, true},
		{"no bounds", "1.0", cpeMatch{Criteria: anyVersion}, true},
		{"exact", "1.2.0", cpeMatch{Criteria: "cpe:2.3:a:v:p:1.2:-:*:*:*:*:*:*"}, true},
		{"exact release candidate", "1.2.0", cpeMatch{Criteria: "cpe:2.3:a:v:p:1.2:rc1:*:*:*:*:*:*"}, false},
		{"exact other", "1.2.1", cpeMatch{Criteria: "cpe:2.3:a:v:p:1.2:*:*:*:*:*:*:*"}, false},
		{"exact escaped", "8.0.32-24", cpeMatch{Criteria: `cpe:2.3:a:v:p:8.0.32\-24:*:*:*:*:*:*:*`}, true},
		{"not applicable", "1.2", cpeMatch{Criteria: "cpe:2.3:a:v:p:-:*:*:*:*:*:*:*"}, false},
		{"other product", "1.2", cpeMatch{Criteria: "cpe:2.3:a:v:other:*:*:*:*:*:*:*:*"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.match.Vulnerable = true
			if got := tt.match.affects("v:p", tt.version); got != tt.want {
				t.Errorf("affects(%q) = %v, want %v", tt.version, got, tt.want)
			}
			tt.match.Vulnerable = false
			if tt.match.affects("v:p", tt.version) {
				t.Error("a match that is not vulnerable must not affect")
			}
		})
	}
}
