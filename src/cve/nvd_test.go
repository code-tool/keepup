package cve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"keepup/src/packagenames"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// newFakeNVD serves testdata/redis.json for redis:redis in pages and 404 for anything else.
func newFakeNVD(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile("testdata/redis.json")
	if err != nil {
		t.Fatal(err)
	}
	var all struct {
		Vulnerabilities []json.RawMessage `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("virtualMatchString") != "cpe:2.3:a:redis:redis" {
			http.NotFound(w, r)
			return
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("startIndex"))
		end := min(start+20, len(all.Vulnerabilities))
		json.NewEncoder(w).Encode(map[string]any{
			"totalResults":    len(all.Vulnerabilities),
			"vulnerabilities": all.Vulnerabilities[start:end],
		})
	}))
	t.Cleanup(server.Close)

	url, interval, delay := nvdBaseURL, nvdRequestInterval, nvdRetryDelay
	nvdBaseURL, nvdRequestInterval, nvdRetryDelay = server.URL, 0, 0
	t.Cleanup(func() { nvdBaseURL, nvdRequestInterval, nvdRetryDelay = url, interval, delay })
}

func TestRunCVECollection(t *testing.T) {
	newFakeNVD(t)
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {
		"absent": {"full_version": "1.0-1"},
		"redis":  {"full_version": "6:7.4.7-1rl1~bookworm1"}
	}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"helm_charts": [{"chart_name": "redis", "version": "7.2.4"}]}`)

	names, err := packagenames.Parse(`{"absent": {"cve": ["no:such"]}, "redis": {"cve": ["redis:redis"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	err = RunCVECollection(context.Background(), con, 60, names)
	if err == nil || !strings.Contains(err.Error(), "no:such") {
		t.Errorf("expected the failed product in the error, got %v", err)
	}

	got := map[string]int{}
	for _, key := range mr.Keys() {
		if strings.HasPrefix(key, "cve:") {
			got[key[strings.LastIndex(key, ":")+1:]]++
		}
	}
	// The same numbers NVD returns for the exact cpeName of each version.
	if len(got) != 2 || got["7.2.4"] != 16 || got["7.4.7"] != 3 {
		t.Errorf("unexpected number of CVEs per version: %v", got)
	}

	summaries, err := LoadSummaries(context.Background(), con)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 2 {
		t.Errorf("expected summaries only for the checked versions, got %v", summaries)
	}
	for _, summary := range summaries {
		total := 0
		for _, count := range summary.Counts {
			total += count
		}
		if total != got[summary.Version] {
			t.Errorf("summary %v doesn't match %d saved CVEs", summary, got[summary.Version])
		}
	}
	if ttl := mr.TTL("cve_summary:redis:7.2.4"); ttl != time.Minute {
		t.Errorf("unexpected summary TTL %v", ttl)
	}

	data, err := mr.Get("cve:CVE-2025-49844:redis:7.2.4")
	if err != nil {
		t.Fatalf("CVE-2025-49844 is missing: %v", err)
	}
	var cve CVE
	if err := json.Unmarshal([]byte(data), &cve); err != nil {
		t.Fatal(err)
	}
	if cve.BaseScore == 0 || cve.BaseSeverity == "" {
		t.Errorf("expected a score, got %+v", cve)
	}
}

func TestRunCVECollection_RedisError(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	con.AddHook(&failScanHook{failOn: 1})
	if err := RunCVECollection(context.Background(), con, 60, packagenames.Map{}); err == nil {
		t.Error("expected an error")
	}
}

func TestIsRetryableError_NetworkAndCancel(t *testing.T) {
	_, err := (&http.Client{Timeout: time.Second}).Get("http://127.0.0.1:1")
	if !isRetryableError(err) {
		t.Errorf("a connection error must be retryable: %v", err)
	}
	if isRetryableError(errors.Join(context.Canceled)) {
		t.Error("cancellation must not be retryable")
	}
}

func TestSelectCVSSMetric_FallsBackToSecondary(t *testing.T) {
	var metrics CVEMetrics
	if err := json.Unmarshal([]byte(`{
		"cvssMetricV31": [{"type": "Secondary", "cvssData": {"baseScore": 7.5, "baseSeverity": "HIGH"}}]
	}`), &metrics); err != nil {
		t.Fatal(err)
	}
	score, severity, found := selectCVSSMetric(metrics)
	if score != 7.5 || severity != "HIGH" || !found {
		t.Errorf("got %v, %v, %v", score, severity, found)
	}
	if _, _, found := selectCVSSMetric(CVEMetrics{}); found {
		t.Error("expected no metric")
	}
}
