package cve

import (
	"context"
	"encoding/json"
	"errors"
	"keepup/src/packagenames"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// tests the RunCVECollection() function
// to verify that it panics when packages can't be read from Redis.
func TestRunCVECollection_PanicsOnRedisError(t *testing.T) {
	server := miniredis.RunT(t)

	con := redis.NewClient(&redis.Options{
		Addr: server.Addr(),
	})
	defer con.Close()

	con.AddHook(&failScanHook{failOn: 1})

	defer func() {
		if recover() == nil {
			t.Errorf("RunCVECollection() did not panic")
		}
	}()

	RunCVECollection(context.Background(), con, 60, packagenames.Map{})
}

// failScanHook fails the SCAN with number failOn:
// 1 = hosts, 2 = clusters.
type failScanHook struct {
	failOn int
	scans  int
}

func (h *failScanHook) DialHook(next redis.DialHook) redis.DialHook {
	return next
}

func (h *failScanHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "scan") {
			h.scans++
			if h.scans == h.failOn {
				err := errors.New("test: scan failed")
				cmd.SetErr(err)
				return err
			}
		}
		return next(ctx, cmd)
	}
}

func (h *failScanHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

// ===== collectPackages: 1. reading hosts (Scan) =====

// tests the collectPackages() function
// to verify that it returns an error when hosts can't be read from Redis.
func TestCollectPackages_HostsRedisError(t *testing.T) {
	server := miniredis.RunT(t)

	con := redis.NewClient(&redis.Options{
		Addr: server.Addr(),
	})
	defer con.Close()

	con.AddHook(&failScanHook{failOn: 1})

	got, err := collectPackages(context.Background(), con, packagenames.Map{})
	if err == nil {
		t.Fatalf("collectPackages() error = nil, want error")
	}

	if !strings.HasPrefix(err.Error(), "scan packages:") {
		t.Errorf("collectPackages() error = %v, want prefix \"scan packages:\"", err)
	}

	if got != nil {
		t.Errorf("collectPackages() = %v, want nil", got)
	}
}

// tests the collectPackages() function
// to verify that no hosts in Redis gives an empty result without error.
func TestCollectPackages_HostsEmpty(t *testing.T) {
	server := miniredis.RunT(t)

	con := redis.NewClient(&redis.Options{
		Addr: server.Addr(),
	})
	defer con.Close()

	got, err := collectPackages(context.Background(), con, packagenames.Map{})
	if err != nil {
		t.Fatalf("collectPackages() error = %v, want nil", err)
	}

	if len(got) != 0 {
		t.Errorf("collectPackages() = %v, want empty", got)
	}
}

// tests the collectPackages() function
// to verify that packages from hosts are read from Redis and returned.
func TestCollectPackages_HostsWithData(t *testing.T) {
	server := miniredis.RunT(t)

	server.Set("11111111-1111-1111-1111-111111111111",
		`{"packages": {"redis": {"current_version": "7.2"}}}`)

	con := redis.NewClient(&redis.Options{
		Addr: server.Addr(),
	})
	defer con.Close()

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{
		"redis": {"cve": {"package": "redis"}}
	}`), &packageNames); err != nil {
		t.Fatalf("failed to parse package names: %v", err)
	}

	got, err := collectPackages(context.Background(), con, packageNames)
	if err != nil {
		t.Fatalf("collectPackages() error = %v, want nil", err)
	}

	want := []Package{
		{Package: "redis", Versions: []string{"7.2"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("collectPackages() = %v, want %v", got, want)
	}
}

// ===== collectPackages: 2. reading clusters (ScanClusters) =====

// tests the collectPackages() function
// to verify that it returns an error when clusters can't be read from Redis.
func TestCollectPackages_ClustersRedisError(t *testing.T) {
	server := miniredis.RunT(t)

	con := redis.NewClient(&redis.Options{
		Addr: server.Addr(),
	})
	defer con.Close()

	con.AddHook(&failScanHook{failOn: 2})

	got, err := collectPackages(context.Background(), con, packagenames.Map{})
	if err == nil {
		t.Fatalf("collectPackages() error = nil, want error")
	}

	if !strings.HasPrefix(err.Error(), "scan clusters:") {
		t.Errorf("collectPackages() error = %v, want prefix \"scan clusters:\"", err)
	}

	if got != nil {
		t.Errorf("collectPackages() = %v, want nil", got)
	}
}

// tests the collectPackages() function
// to verify that no clusters in Redis gives an empty result without error.
func TestCollectPackages_ClustersEmpty(t *testing.T) {
	server := miniredis.RunT(t)

	con := redis.NewClient(&redis.Options{
		Addr: server.Addr(),
	})
	defer con.Close()

	got, err := collectPackages(context.Background(), con, packagenames.Map{})
	if err != nil {
		t.Fatalf("collectPackages() error = %v, want nil", err)
	}

	if len(got) != 0 {
		t.Errorf("collectPackages() = %v, want empty", got)
	}
}

// tests the collectPackages() function
// to verify that charts from clusters are read from Redis and returned.
func TestCollectPackages_ClustersWithData(t *testing.T) {
	server := miniredis.RunT(t)

	server.Set("22222222-2222-2222-2222-222222222222",
		`{"helm_charts": [{"chart_name": "elasticsearch", "version": "8.5.1"}]}`)

	con := redis.NewClient(&redis.Options{
		Addr: server.Addr(),
	})
	defer con.Close()

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{
		"elasticsearch": {"cve": {"package": "elasticsearch"}}
	}`), &packageNames); err != nil {
		t.Fatalf("failed to parse package names: %v", err)
	}

	got, err := collectPackages(context.Background(), con, packageNames)
	if err != nil {
		t.Fatalf("collectPackages() error = %v, want nil", err)
	}

	want := []Package{
		{Package: "elasticsearch", Versions: []string{"8.5.1"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("collectPackages() = %v, want %v", got, want)
	}
}

// ===== collectPackages: 3. collecting package → versions =====

// tests the collectPackages() function
// to verify that packages and charts with an empty name are skipped
func TestCollectPackages_SkipsEmptyName(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"": {"current_version": "1.0"}, "mysql": {"current_version": "8.0"}}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"helm_charts": [{"chart_name": "", "version": "1.0"}]}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"": {"cve": {"package": "empty"}}, "mysql": {"cve": {"package": "mysql"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "mysql", Versions: []string{"8.0"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the collectPackages() function
// to verify that packages and charts with an empty version are skipped
func TestCollectPackages_SkipsEmptyVersion(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"redis": {"current_version": ""}, "mysql": {"current_version": "8.0"}}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"helm_charts": [{"chart_name": "elasticsearch", "version": ""}]}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"redis": {"cve": {"package": "redis"}}, "mysql": {"cve": {"package": "mysql"}}, "elasticsearch": {"cve": {"package": "elasticsearch"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "mysql", Versions: []string{"8.0"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the collectPackages() function
// to verify that packages and charts with the "unknown" version are skipped
func TestCollectPackages_SkipsUnknownVersion(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"redis": {"current_version": "unknown"}, "mysql": {"current_version": "8.0"}}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"helm_charts": [{"chart_name": "elasticsearch", "version": "unknown"}]}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"redis": {"cve": {"package": "redis"}}, "mysql": {"cve": {"package": "mysql"}}, "elasticsearch": {"cve": {"package": "elasticsearch"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "mysql", Versions: []string{"8.0"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the collectPackages() function
// to verify that the same package version on two hosts is kept only once
func TestCollectPackages_DuplicateVersionsMerged(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"redis": {"current_version": "7.2"}}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"packages": {"redis": {"current_version": "7.2"}}}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"redis": {"cve": {"package": "redis"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "redis", Versions: []string{"7.2"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the collectPackages() function
// to verify that a host package and a chart with the same name
// are merged into one package with both versions
func TestCollectPackages_HostAndChartSameName(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"elasticsearch": {"current_version": "8.5"}}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"helm_charts": [{"chart_name": "elasticsearch", "version": "8.5.1"}]}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"elasticsearch": {"cve": {"package": "elasticsearch"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "elasticsearch", Versions: []string{"8.5", "8.5.1"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// ===== collectPackages: 4. renaming by map =====

// tests the collectPackages() function
// to verify that packages absent in the package names map are skipped
func TestCollectPackages_SkipsAbsentInMap(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"redis": {"current_version": "7.2"}, "mysql": {"current_version": "8.0"}}}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"mysql": {"cve": {"package": "mysql"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "mysql", Versions: []string{"8.0"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the collectPackages() function
// to verify that a package is renamed to its CVE name from the map
func TestCollectPackages_RenamesByMap(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"debian": {"current_version": "12"}}}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"debian": {"cve": {"package": "debian_linux"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "debian_linux", Versions: []string{"12"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the collectPackages() function
// to verify that two package names mapped to one CVE name
// are merged into one package with all versions
func TestCollectPackages_TwoNamesMerged(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"postgresql": {"current_version": "15"}}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"packages": {"postgresql": {"current_version": "16"}}}`)
	mr.Set("33333333-3333-3333-3333-333333333333", `{"packages": {"postgres": {"current_version": "17"}}}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"postgresql": {"cve": {"package": "postgresql"}}, "postgres": {"cve": {"package": "postgresql"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{{Package: "postgresql", Versions: []string{"15", "16", "17"}}}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the collectPackages() function
// to verify that an empty package names map returns an empty result
func TestCollectPackages_EmptyMap(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"redis": {"current_version": "7.2"}}}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

func TestCollectPackages_SkipsEmptyCVEName(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"redis": {"current_version": "7.2"}}}`)

	names, err := packagenames.Parse(`{"redis": {"eol": {"package": "redis"}}}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	result, err := collectPackages(context.Background(), con, names)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("expected no packages, got %v", result)
	}
}

// ===== collectPackages: 5. sorting result =====

// tests the collectPackages() function
// to verify that the result is sorted by package name
// and versions inside each package are sorted
func TestCollectPackages_SortsPackagesAndVersions(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("11111111-1111-1111-1111-111111111111", `{"packages": {"redis": {"current_version": "7.2"}, "mysql": {"current_version": "8.0"}}}`)
	mr.Set("22222222-2222-2222-2222-222222222222", `{"packages": {"redis": {"current_version": "6.2"}, "elasticsearch": {"current_version": "8.5"}}}`)
	mr.Set("33333333-3333-3333-3333-333333333333", `{"packages": {"redis": {"current_version": "7.0"}}}`)

	var packageNames packagenames.Map
	if err := json.Unmarshal([]byte(`{"redis": {"cve": {"package": "redis"}}, "mysql": {"cve": {"package": "mysql"}}, "elasticsearch": {"cve": {"package": "elasticsearch"}}}`), &packageNames); err != nil {
		t.Fatalf("unmarshal packageNames: %v", err)
	}

	result, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := []Package{
		{Package: "elasticsearch", Versions: []string{"8.5"}},
		{Package: "mysql", Versions: []string{"8.0"}},
		{Package: "redis", Versions: []string{"6.2", "7.0", "7.2"}},
	}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("expected %v, got %v", expected, result)
	}
}

// tests the extractUniqueCPEs() function
// to verify that non-deprecated CPEs are correctly added to the result list.
func TestExtractUniqueCPEs_NonDeprecated(t *testing.T) {
	result := CPEResponse{
		Products: []CPEProduct{
			{
				CPE: struct {
					Deprecated   bool   `json:"deprecated"`
					CPEName      string `json:"cpeName"`
					DeprecatedBy []struct {
						CPEName string `json:"cpeName"`
					} `json:"deprecatedBy"`
				}{
					Deprecated: false,
					CPEName:    "cpe:2.3:a:nginx:nginx:1.28.0",
				},
			},
		},
	}

	got := extractUniqueCPEs(result)
	want := []string{
		"cpe:2.3:a:nginx:nginx:1.28.0",
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("extractUniqueCPEs() = %v, want %v", got, want)
	}
}

// tests the isRetryableError() function
// to verify that HTTP 429 Too Many Requests from NVD is retryable.
func TestIsRetryableError_TooManyRequests(t *testing.T) {
	got := isRetryableError(&HTTPStatusError{StatusCode: 429})
	want := true

	if got != want {
		t.Errorf("isRetryableError() = %v, want %v", got, want)
	}
}

// tests the isRetryableError() function
// to verify that NVD server errors are retryable,
// checking both borders of the 500–599 range.
func TestIsRetryableError_ServerErrors(t *testing.T) {
	for _, statusCode := range []int{500, 599} {
		got := isRetryableError(&HTTPStatusError{StatusCode: statusCode})
		want := true

		if got != want {
			t.Errorf("isRetryableError(%d) = %v, want %v", statusCode, got, want)
		}
	}
}

// tests the isRetryableError() function
// to verify that other HTTP statuses from NVD are not retryable,
// including 499 right below the 500–599 range.
func TestIsRetryableError_OtherStatuses(t *testing.T) {
	for _, statusCode := range []int{404, 499} {
		got := isRetryableError(&HTTPStatusError{StatusCode: statusCode})
		want := false

		if got != want {
			t.Errorf("isRetryableError(%d) = %v, want %v", statusCode, got, want)
		}
	}
}

// tests the isRetryableError() function
// to verify that a plain error (not HTTP status, not network timeout)
// is not retryable.
func TestIsRetryableError_PlainError(t *testing.T) {
	got := isRetryableError(errors.New("test: plain error"))
	want := false

	if got != want {
		t.Errorf("isRetryableError() = %v, want %v", got, want)
	}
}

// tests the extractUniqueCPEs() function
// to verify that deprecated CPEs are replaced with the values from DeprecatedBy,
// which are added to the result list instead of the original deprecated CPE.
func TestExtractUniqueCPEs_Deprecated(t *testing.T) {
	result := CPEResponse{
		Products: []CPEProduct{
			{
				CPE: struct {
					Deprecated   bool   `json:"deprecated"`
					CPEName      string `json:"cpeName"`
					DeprecatedBy []struct {
						CPEName string `json:"cpeName"`
					} `json:"deprecatedBy"`
				}{
					Deprecated: true,
					CPEName:    "cpe:2.3:a:nginx:nginx:1.20.0",
					DeprecatedBy: []struct {
						CPEName string `json:"cpeName"`
					}{
						{CPEName: "cpe:2.3:a:nginx:nginx:1.20.1"},
						{CPEName: "cpe:2.3:a:nginx:nginx:1.20.2"},
					},
				},
			},
		},
	}

	got := extractUniqueCPEs(result)
	want := []string{
		"cpe:2.3:a:nginx:nginx:1.20.1",
		"cpe:2.3:a:nginx:nginx:1.20.2",
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("extractUniqueCPEs() = %v, want %v", got, want)
	}
}

// tests the extractUniqueCPEs() function
// to verify that duplicate CPEs are removed from the result list
// while preserving the order of their first occurrence.
func TestExtractUniqueCPEs_Duplicates(t *testing.T) {
	result := CPEResponse{
		Products: []CPEProduct{
			{
				CPE: struct {
					Deprecated   bool   `json:"deprecated"`
					CPEName      string `json:"cpeName"`
					DeprecatedBy []struct {
						CPEName string `json:"cpeName"`
					} `json:"deprecatedBy"`
				}{
					Deprecated: false,
					CPEName:    "cpe:2.3:a:nginx:nginx:1.28.0",
				},
			},
			{
				CPE: struct {
					Deprecated   bool   `json:"deprecated"`
					CPEName      string `json:"cpeName"`
					DeprecatedBy []struct {
						CPEName string `json:"cpeName"`
					} `json:"deprecatedBy"`
				}{
					Deprecated: false,
					CPEName:    "cpe:2.3:a:nginx:nginx:1.28.0",
				},
			},
		},
	}

	got := extractUniqueCPEs(result)
	want := []string{
		"cpe:2.3:a:nginx:nginx:1.28.0",
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("extractUniqueCPEs() = %v, want %v", got, want)
	}
}

// tests the selectCVSSMetric() function
// to verify that CVSS 4.0 has priority over 3.1
// when both have a Primary metric.
func TestSelectCVSSMetric_Priority(t *testing.T) {
	var metrics CVEMetrics
	if err := json.Unmarshal([]byte(`{
		"cvssMetricV40": [{"type": "Primary", "cvssData": {"baseScore": 9.3, "baseSeverity": "CRITICAL"}}],
		"cvssMetricV31": [{"type": "Primary", "cvssData": {"baseScore": 7.5, "baseSeverity": "HIGH"}}]
	}`), &metrics); err != nil {
		t.Fatalf("unmarshal metrics: %v", err)
	}

	gotScore, gotSeverity, gotFound := selectCVSSMetric(metrics)
	wantScore, wantSeverity, wantFound := 9.3, "CRITICAL", true

	if gotScore != wantScore || gotSeverity != wantSeverity || gotFound != wantFound {
		t.Errorf("selectCVSSMetric() = %v, %v, %v, want %v, %v, %v", gotScore, gotSeverity, gotFound, wantScore, wantSeverity, wantFound)
	}
}

// tests the selectCVSSMetric() function
// to verify that non-Primary metrics are skipped
// and the next CVSS version with a Primary metric is used.
func TestSelectCVSSMetric_SkipsNonPrimary(t *testing.T) {
	var metrics CVEMetrics
	if err := json.Unmarshal([]byte(`{
		"cvssMetricV40": [{"type": "Secondary", "cvssData": {"baseScore": 9.3, "baseSeverity": "CRITICAL"}}],
		"cvssMetricV31": [{"type": "Primary", "cvssData": {"baseScore": 7.5, "baseSeverity": "HIGH"}}]
	}`), &metrics); err != nil {
		t.Fatalf("unmarshal metrics: %v", err)
	}

	gotScore, gotSeverity, gotFound := selectCVSSMetric(metrics)
	wantScore, wantSeverity, wantFound := 7.5, "HIGH", true

	if gotScore != wantScore || gotSeverity != wantSeverity || gotFound != wantFound {
		t.Errorf("selectCVSSMetric() = %v, %v, %v, want %v, %v, %v", gotScore, gotSeverity, gotFound, wantScore, wantSeverity, wantFound)
	}
}

// tests the selectCVSSMetric() function
// to verify that for CVSS 2.0 the severity is taken from metric.BaseSeverity,
// not from cvssData.
func TestSelectCVSSMetric_V2Severity(t *testing.T) {
	var metrics CVEMetrics
	if err := json.Unmarshal([]byte(`{
		"cvssMetricV2": [{"type": "Primary", "baseSeverity": "MEDIUM", "cvssData": {"baseScore": 5.0, "baseSeverity": "LOW"}}]
	}`), &metrics); err != nil {
		t.Fatalf("unmarshal metrics: %v", err)
	}

	gotScore, gotSeverity, gotFound := selectCVSSMetric(metrics)
	wantScore, wantSeverity, wantFound := 5.0, "MEDIUM", true

	if gotScore != wantScore || gotSeverity != wantSeverity || gotFound != wantFound {
		t.Errorf("selectCVSSMetric() = %v, %v, %v, want %v, %v, %v", gotScore, gotSeverity, gotFound, wantScore, wantSeverity, wantFound)
	}
}

// tests the selectCVSSMetric() function
// to verify that without any Primary metric
// it returns 0, empty severity and found = false.
func TestSelectCVSSMetric_NoPrimary(t *testing.T) {
	var metrics CVEMetrics
	if err := json.Unmarshal([]byte(`{
		"cvssMetricV31": [{"type": "Secondary", "cvssData": {"baseScore": 7.5, "baseSeverity": "HIGH"}}]
	}`), &metrics); err != nil {
		t.Fatalf("unmarshal metrics: %v", err)
	}

	gotScore, gotSeverity, gotFound := selectCVSSMetric(metrics)
	wantScore, wantSeverity, wantFound := 0.0, "", false

	if gotScore != wantScore || gotSeverity != wantSeverity || gotFound != wantFound {
		t.Errorf("selectCVSSMetric() = %v, %v, %v, want %v, %v, %v", gotScore, gotSeverity, gotFound, wantScore, wantSeverity, wantFound)
	}
}

// tests the parseCVEs() function
// to verify that invalid JSON returns an error
func TestParseCVEs_InvalidJSON(t *testing.T) {
	_, err := parseCVEs([]byte(`{"vulnerabilities": [`), "redis", "7.2")

	got := err != nil
	want := true

	if got != want {
		t.Errorf("parseCVEs() error = %v, want %v", got, want)
	}
}

// tests the parseCVEs() function
// to verify that score and severity come from the metric,
// and package and version come from the parameters
func TestParseCVEs_WithMetric(t *testing.T) {
	body := `{
		"vulnerabilities": [
			{"cve": {"id": "CVE-2023-0001", "metrics": {
				"cvssMetricV31": [{"type": "Primary", "cvssData": {"baseScore": 7.5, "baseSeverity": "HIGH"}}]
			}}}
		]
	}`

	got, err := parseCVEs([]byte(body), "redis", "7.2")
	if err != nil {
		t.Fatalf("parseCVEs() error = %v", err)
	}

	want := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseCVEs() = %v, want %v", got, want)
	}
}

// tests the parseCVEs() function
// to verify that a CVE without a Primary metric stays in the list
// with score 0 and empty severity
func TestParseCVEs_NoPrimaryMetric(t *testing.T) {
	body := `{
		"vulnerabilities": [
			{"cve": {"id": "CVE-2023-0002", "metrics": {
				"cvssMetricV31": [{"type": "Secondary", "cvssData": {"baseScore": 9.8, "baseSeverity": "CRITICAL"}}]
			}}}
		]
	}`

	got, err := parseCVEs([]byte(body), "redis", "7.2")
	if err != nil {
		t.Fatalf("parseCVEs() error = %v", err)
	}

	want := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0002", Package: "redis", Version: "7.2", BaseScore: 0, BaseSeverity: ""}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseCVEs() = %v, want %v", got, want)
	}
}

// tests the parseCVEs() function
// to verify that a response without vulnerabilities
// returns an empty result without an error
func TestParseCVEs_EmptyVulnerabilities(t *testing.T) {
	got, err := parseCVEs([]byte(`{"vulnerabilities": []}`), "redis", "7.2")
	if err != nil {
		t.Fatalf("parseCVEs() error = %v", err)
	}

	want := 0

	if len(got) != want {
		t.Errorf("parseCVEs() = %v, want %v items", len(got), want)
	}
}

// tests the deduplicateVulnerabilities() function
// to verify that vulnerabilities with the same ID, package and version
// are kept only once
func TestDeduplicateVulnerabilities_RemovesDuplicates(t *testing.T) {
	vulnerabilities := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	got := deduplicateVulnerabilities(vulnerabilities)
	want := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("deduplicateVulnerabilities() = %v, want %v", got, want)
	}
}

// tests the deduplicateVulnerabilities() function
// to verify that vulnerabilities with the same ID but different versions
// are both kept
func TestDeduplicateVulnerabilities_SameIDDifferentVersion(t *testing.T) {
	vulnerabilities := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.4", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	got := deduplicateVulnerabilities(vulnerabilities)
	want := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.4", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("deduplicateVulnerabilities() = %v, want %v", got, want)
	}
}

// tests the deduplicateVulnerabilities() function
// to verify that an empty input returns an empty result
func TestDeduplicateVulnerabilities_Empty(t *testing.T) {
	got := deduplicateVulnerabilities([]Vulnerability{})
	want := 0

	if len(got) != want {
		t.Errorf("deduplicateVulnerabilities() = %v, want %v items", len(got), want)
	}
}

// tests the saveCVEsToRedis() function
// to verify that a CVE is saved as JSON under the cve:<ID>:<Package>:<Version> key
func TestSaveCVEsToRedis_SavesData(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	vulnerabilities := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	if err := saveCVEsToRedis(context.Background(), con, vulnerabilities, 3600); err != nil {
		t.Fatalf("saveCVEsToRedis() error = %v", err)
	}

	got, err := mr.Get("cve:CVE-2023-0001:redis:7.2")
	if err != nil {
		t.Fatalf("key not found: %v", err)
	}
	want := `{"id":"CVE-2023-0001","package":"redis","version":"7.2","baseScore":7.5,"baseSeverity":"HIGH"}`

	if got != want {
		t.Errorf("saveCVEsToRedis() = %v, want %v", got, want)
	}
}

// tests the saveCVEsToRedis() function
// to verify that the key gets the TTL from the ttlSeconds parameter
func TestSaveCVEsToRedis_SetsTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	vulnerabilities := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	if err := saveCVEsToRedis(context.Background(), con, vulnerabilities, 3600); err != nil {
		t.Fatalf("saveCVEsToRedis() error = %v", err)
	}

	got := mr.TTL("cve:CVE-2023-0001:redis:7.2")
	want := 3600 * time.Second

	if got != want {
		t.Errorf("saveCVEsToRedis() TTL = %v, want %v", got, want)
	}
}

// tests the saveCVEsToRedis() function
// to verify that a Redis error is returned
func TestSaveCVEsToRedis_RedisError(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.SetError("ERR test error")

	vulnerabilities := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	err := saveCVEsToRedis(context.Background(), con, vulnerabilities, 3600)

	got := err != nil
	want := true

	if got != want {
		t.Errorf("saveCVEsToRedis() error = %v, want %v", got, want)
	}
}

// tests the saveCVEsToRedis() function
// to verify that an empty list writes nothing to Redis and returns no error
func TestSaveCVEsToRedis_Empty(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	if err := saveCVEsToRedis(context.Background(), con, []Vulnerability{}, 3600); err != nil {
		t.Fatalf("saveCVEsToRedis() error = %v", err)
	}

	got := len(mr.Keys())
	want := 0

	if got != want {
		t.Errorf("saveCVEsToRedis() keys = %v, want %v", got, want)
	}
}

// tests the LoadCVEsFromRedis() function
// to verify that a CVE saved as JSON under a cve:* key is loaded
func TestLoadCVEsFromRedis_LoadsData(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.Set("cve:CVE-2023-0001:redis:7.2", `{"id":"CVE-2023-0001","package":"redis","version":"7.2","baseScore":7.5,"baseSeverity":"HIGH"}`)

	got, err := LoadCVEsFromRedis(context.Background(), con)
	if err != nil {
		t.Fatalf("LoadCVEsFromRedis() error = %v", err)
	}

	want := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("LoadCVEsFromRedis() = %v, want %v", got, want)
	}
}

// tests the LoadCVEsFromRedis() function
// to verify that keys without the cve: prefix are skipped
func TestLoadCVEsFromRedis_SkipsOtherKeys(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.Set("cve:CVE-2023-0001:redis:7.2", `{"id":"CVE-2023-0001","package":"redis","version":"7.2","baseScore":7.5,"baseSeverity":"HIGH"}`)
	mr.Set("eol_cache:all_packages", `{"package": {}}`)

	got, err := LoadCVEsFromRedis(context.Background(), con)
	if err != nil {
		t.Fatalf("LoadCVEsFromRedis() error = %v", err)
	}

	want := []Vulnerability{
		{CVE: CVE{ID: "CVE-2023-0001", Package: "redis", Version: "7.2", BaseScore: 7.5, BaseSeverity: "HIGH"}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("LoadCVEsFromRedis() = %v, want %v", got, want)
	}
}

// tests the LoadCVEsFromRedis() function
// to verify that a Redis error is returned
func TestLoadCVEsFromRedis_RedisError(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.SetError("ERR test error")

	_, err := LoadCVEsFromRedis(context.Background(), con)

	got := err != nil
	want := true

	if got != want {
		t.Errorf("LoadCVEsFromRedis() error = %v, want %v", got, want)
	}
}

// tests the LoadCVEsFromRedis() function
// to verify that invalid JSON in a cve:* key returns an error
func TestLoadCVEsFromRedis_InvalidJSON(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	mr.Set("cve:CVE-2023-0001:redis:7.2", `not json`)

	_, err := LoadCVEsFromRedis(context.Background(), con)

	got := err != nil
	want := true

	if got != want {
		t.Errorf("LoadCVEsFromRedis() error = %v, want %v", got, want)
	}
}

// tests the LoadCVEsFromRedis() function
// to verify that an empty Redis returns an empty result without an error
func TestLoadCVEsFromRedis_Empty(t *testing.T) {
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	got, err := LoadCVEsFromRedis(context.Background(), con)
	if err != nil {
		t.Fatalf("LoadCVEsFromRedis() error = %v", err)
	}

	want := 0

	if len(got) != want {
		t.Errorf("LoadCVEsFromRedis() = %v, want %v items", len(got), want)
	}
}
