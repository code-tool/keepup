package handler

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestRequestLogs(t *testing.T) {
	client := newTestClient(t)
	packages := (&PackageVersionsHandler{PackageVersions: &PackageVersionss{}, Client: client, Context: context.Background(), ApiToken: "s3cr3t", TTL: 60}).Handler()
	clusters := (&KubernetesClusterMiddleware{Clusters: &KubernetesClusters{}, Client: client, Context: context.Background(), ApiToken: "s3cr3t", TTL: 60}).Handler()

	const pkgPath, clusterPath = "/package-version", "/helm-cluster"
	cases := []struct {
		name, path, token, body string
		status                  int
		want                    []string
		noWarning               bool
	}{
		{"package", pkgPath, "s3cr3t", `{"packages":{"team":"team-a","host_ip":"192.0.2.10","data_center":"dc1","php":"unknown"}}`, 200,
			[]string{"status=200", `team="team-a"`, `host_ip="192.0.2.10"`, `data_center="dc1"`, "packages=1", `xff="198.51.100.7, 203.0.113.5"`, `user_agent="agent/1"`}, true},
		{"package, unknown team", pkgPath, "s3cr3t", `{"packages":{"team":"unknown"}}`, 200, []string{"WARNING=no-team", `team="unknown"`}, false},
		{"package, bad environment", pkgPath, "s3cr3t", `{"packages":{"team":"team-a","environment":"dev"}}`, 400, []string{"status=400", `team="team-a"`, `environment="dev"`, "error="}, true},
		{"package, bad JSON", pkgPath, "s3cr3t", `{`, 400, []string{"status=400", "error="}, true},
		{"cluster, no team", clusterPath, "s3cr3t", `{"cluster_name":"c1"}`, 201, []string{"status=201", "WARNING=no-team", `team=""`, `cluster="c1"`, "charts=0"}, false},
		{"cluster, bad environment", clusterPath, "s3cr3t", `{"cluster_name":"c1","team":"team-a","environment":"dev"}`, 400, []string{"status=400", `cluster="c1"`, "error="}, true},
		{"cluster, bad JSON", clusterPath, "s3cr3t", `{`, 400, []string{"status=400", "error="}, true},
		{"wrong token", pkgPath, "wr0ng", `{}`, 403, []string{"status=403", "invalid x-api-token", "198.51.100.7"}, true},
		{"forged line", clusterPath, "s3cr3t", `{"cluster_name":"c1","team":"a\nPUT /fake"}`, 201, []string{`team="a\nPUT /fake"`}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log.SetOutput(&buf)
			defer log.SetOutput(os.Stderr)

			r := httptest.NewRequest(http.MethodPut, tc.path, strings.NewReader(tc.body))
			r.Header.Set("x-api-token", tc.token)
			r.Header.Add("X-Forwarded-For", "198.51.100.7")
			r.Header.Add("X-Forwarded-For", "203.0.113.5")
			r.Header.Set("User-Agent", "agent/1")
			w := httptest.NewRecorder()
			if tc.path == pkgPath {
				packages(w, r)
			} else {
				clusters(w, r)
			}

			got := buf.String()
			if w.Code != tc.status {
				t.Errorf("status = %d, want %d", w.Code, tc.status)
			}
			if strings.Count(got, "\n") != 1 {
				t.Errorf("want one log line, got %q", got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("log %q does not contain %q", got, want)
				}
			}
			if tc.noWarning && strings.Contains(got, "WARNING") {
				t.Errorf("unexpected warning in %q", got)
			}
			if strings.Contains(got, tc.token) {
				t.Errorf("token leaked into %q", got)
			}
		})
	}
}
