package cve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"keepup/src/handler"
	"keepup/src/packagenames"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/redis/go-redis/v9"
)

var clientConnection = &http.Client{
	Timeout: 30 * time.Second,
}

type Package struct {
	Package  string   `json:"package"`
	Versions []string `json:"version"`
}

type CPEProduct struct {
	CPE struct {
		Deprecated   bool   `json:"deprecated"`
		CPEName      string `json:"cpeName"`
		DeprecatedBy []struct {
			CPEName string `json:"cpeName"`
		} `json:"deprecatedBy"`
	} `json:"cpe"`
}

type CPEResponse struct {
	Products []CPEProduct `json:"products"`
}

type CVE struct {
	ID           string  `json:"id"`
	Package      string  `json:"package"`
	Version      string  `json:"version"`
	BaseScore    float64 `json:"baseScore"`
	BaseSeverity string  `json:"baseSeverity"`
}

type NVDResponse struct {
	Vulnerabilities []struct {
		CVE struct {
			ID      string     `json:"id"`
			Metrics CVEMetrics `json:"metrics"`
		} `json:"cve"`
	} `json:"vulnerabilities"`
}

type Vulnerability struct {
	CVE CVE `json:"cve"`
}

type CVSSMetric struct {
	Type         string `json:"type"`
	BaseSeverity string `json:"baseSeverity"`
	CVSSData     struct {
		Version      string  `json:"version"`
		BaseScore    float64 `json:"baseScore"`
		BaseSeverity string  `json:"baseSeverity"`
	} `json:"cvssData"`
}

type CVEMetrics struct {
	CVSSMetricV40 []CVSSMetric `json:"cvssMetricV40"`
	CVSSMetricV31 []CVSSMetric `json:"cvssMetricV31"`
	CVSSMetricV30 []CVSSMetric `json:"cvssMetricV30"`
	CVSSMetricV2  []CVSSMetric `json:"cvssMetricV2"`
}

type HTTPStatusError struct {
	StatusCode int
	Status     string
}

func RunCVECollection(ctx context.Context, con *redis.Client, ttlSeconds int, packageNames packagenames.Map) {
	packages, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		panic(err)
	}

	var vulnerabilities []Vulnerability

	for _, pkg := range packages {
		for _, appVersion := range pkg.Versions {

			log.Printf("Get CPE app: %s version: %s", pkg.Package, appVersion)
			requestURL := buildCPEsURL(pkg.Package, appVersion)

			var result CPEResponse
			var err error

			for attempt := 1; attempt <= 5; attempt++ {
				result, err = fetchCPEsFromNVD(requestURL, pkg.Package, appVersion)

				if err == nil {
					break
				}
				if !isRetryableError(err) {
					panic(err)
				}
				if attempt == 5 {
					panic(err)
				}

				log.Printf("Fetch CPEs failed (attempt %d/5): %v. Retrying in 60 seconds", attempt, err)
				sleep(60)
			}
			sleep(5)
			if len(result.Products) == 0 {
				continue
			}

			sortedList := extractUniqueCPEs(result)

			for _, cpeName := range sortedList {
				log.Printf("Get CVE %s", cpeName)
				requestURL := buildCVEsURL(cpeName)
				var cveList []Vulnerability
				var err error

				for attempt := 1; attempt <= 5; attempt++ {
					cveList, err = fetchCVEsByCPE(requestURL, pkg.Package, appVersion)

					if err == nil {
						break
					}
					if !isRetryableError(err) {
						panic(err)
					}
					if attempt == 5 {
						panic(err)
					}

					log.Printf("Fetch CVEs failed (attempt %d/5): %v. Retrying in 60 seconds", attempt, err)
					sleep(60)
				}
				sleep(10)

				vulnerabilities = append(vulnerabilities, cveList...)
			}
		}
	}

	uniqueVulnerabilities := deduplicateVulnerabilities(vulnerabilities)

	if err := saveCVEsToRedis(ctx, con, uniqueVulnerabilities, ttlSeconds); err != nil {
		panic(err)
	}

	log.Println("CVEs saved to Redis")
}

func sleep(seconds int) {
	time.Sleep(time.Duration(seconds) * time.Second)
}

func collectPackages(ctx context.Context, con *redis.Client, packageNames packagenames.Map) ([]Package, error) {
	var packageVersions handler.PackageVersionss
	hosts, err := packageVersions.Scan(ctx, con)
	if err != nil {
		return nil, fmt.Errorf("scan packages: %w", err)
	}

	var kubernetesClusters handler.KubernetesClusters
	clusters, err := kubernetesClusters.ScanClusters(ctx, con)
	if err != nil {
		return nil, fmt.Errorf("scan clusters: %w", err)
	}

	versionsByPackage := make(map[string]map[string]bool)

	for _, host := range hosts.Items {
		for packageName, detail := range host.Packages {
			version := detail.CurrentVersion

			if packageName == "" || version == "" || version == "unknown" {
				continue
			}

			if _, exists := versionsByPackage[packageName]; !exists {
				versionsByPackage[packageName] = make(map[string]bool)
			}

			versionsByPackage[packageName][version] = true
		}
	}

	for _, cluster := range clusters.Items {
		for _, chart := range cluster.HelmCharts {
			packageName := chart.ChartName
			version := chart.ChartVersion

			if packageName == "" || version == "" || version == "unknown" {
				continue
			}

			if _, exists := versionsByPackage[packageName]; !exists {
				versionsByPackage[packageName] = make(map[string]bool)
			}

			versionsByPackage[packageName][version] = true
		}
	}

	cveVersionsByPackage := make(map[string]map[string]bool)

	for packageName, versions := range versionsByPackage {
		names, exists := packageNames[packageName]
		if !exists {
			log.Printf("CVE: %s skipping because absent in map", packageName)
			continue
		}
		if names.CVE.Package == "" {
			continue
		}

		if _, exists := cveVersionsByPackage[names.CVE.Package]; !exists {
			cveVersionsByPackage[names.CVE.Package] = make(map[string]bool)
		}

		for version := range versions {
			cveVersionsByPackage[names.CVE.Package][version] = true
		}
	}

	result := make([]Package, 0, len(cveVersionsByPackage))

	for packageName, uniqueVersions := range cveVersionsByPackage {
		versions := make([]string, 0, len(uniqueVersions))

		for version := range uniqueVersions {
			versions = append(versions, version)
		}

		sort.Strings(versions)

		result = append(result, Package{
			Package:  packageName,
			Versions: versions,
		})
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Package < result[j].Package
	})

	return result, nil
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("NVD API returned status: %d %s", e.StatusCode, e.Status)
}

func isRetryableError(err error) bool {
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == http.StatusTooManyRequests ||
			httpErr.StatusCode >= 500 && httpErr.StatusCode <= 599
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	return false
}

func buildCPEsURL(packageName string, version string) string {
	return "https://services.nvd.nist.gov/rest/json/cpes/2.0?cpeMatchString=" +
		url.QueryEscape(fmt.Sprintf("cpe:2.3:*:*:%s:%s*", packageName, version))
}

func fetchCPEsFromNVD(requestURL string, packageName string, version string) (CPEResponse, error) {
	resp, err := clientConnection.Get(requestURL)
	if err != nil {
		return CPEResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return CPEResponse{}, &HTTPStatusError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return CPEResponse{}, err
	}

	var result CPEResponse

	err = json.Unmarshal(body, &result)
	if err != nil {
		return CPEResponse{}, err
	}

	if len(result.Products) == 0 {
		log.Printf("No CPE products found for package=%s version=%s", packageName, version)
	}

	return result, nil
}

func extractUniqueCPEs(result CPEResponse) []string {
	var rowList []string

	for _, product := range result.Products {
		cpe := product.CPE

		if !cpe.Deprecated {
			rowList = append(rowList, cpe.CPEName)
			continue
		}

		for _, deprecatedBy := range cpe.DeprecatedBy {
			rowList = append(rowList, deprecatedBy.CPEName)
		}
	}

	seen := make(map[string]bool)
	var sortedList []string

	for _, cpeName := range rowList {
		if !seen[cpeName] {
			seen[cpeName] = true
			sortedList = append(sortedList, cpeName)
		}
	}

	return sortedList
}

func selectCVSSMetric(metrics CVEMetrics) (float64, string, bool) {
	versions := []struct {
		name    string
		metrics []CVSSMetric
	}{
		{"4.0", metrics.CVSSMetricV40},
		{"3.1", metrics.CVSSMetricV31},
		{"3.0", metrics.CVSSMetricV30},
		{"2.0", metrics.CVSSMetricV2},
	}

	for _, version := range versions {
		for _, metric := range version.metrics {
			if metric.Type != "Primary" {
				continue
			}

			severity := metric.CVSSData.BaseSeverity
			if version.name == "2.0" {
				severity = metric.BaseSeverity
			}

			return metric.CVSSData.BaseScore, severity, true
		}
	}

	return 0, "", false
}

func parseCVEs(body []byte, packageName string, version string) ([]Vulnerability, error) {
	var nvdResult NVDResponse

	err := json.Unmarshal(body, &nvdResult)
	if err != nil {
		return nil, err
	}

	var vulnerabilities []Vulnerability

	for _, item := range nvdResult.Vulnerabilities {
		baseScore, baseSeverity, found := selectCVSSMetric(item.CVE.Metrics)

		cve := CVE{
			ID:      item.CVE.ID,
			Package: packageName,
			Version: version,
		}

		if found {
			cve.BaseScore = baseScore
			cve.BaseSeverity = baseSeverity
		}

		vulnerabilities = append(vulnerabilities, Vulnerability{
			CVE: cve,
		})
	}

	return vulnerabilities, nil
}

func buildCVEsURL(cpeName string) string {
	return "https://services.nvd.nist.gov/rest/json/cves/2.0?cpeName=" +
		url.QueryEscape(cpeName)
}

func fetchCVEsByCPE(requestURL string, packageName string, version string) ([]Vulnerability, error) {
	resp, err := clientConnection.Get(requestURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, &HTTPStatusError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	return parseCVEs(body, packageName, version)
}

func deduplicateVulnerabilities(vulnerabilities []Vulnerability) []Vulnerability {
	type key struct {
		ID      string
		Package string
		Version string
	}

	seen := make(map[key]struct{})
	unique := make([]Vulnerability, 0, len(vulnerabilities))

	for _, vulnerability := range vulnerabilities {
		cve := vulnerability.CVE

		currentKey := key{
			ID:      cve.ID,
			Package: cve.Package,
			Version: cve.Version,
		}

		if _, exists := seen[currentKey]; exists {
			continue
		}

		seen[currentKey] = struct{}{}
		unique = append(unique, vulnerability)
	}

	return unique
}

func saveCVEsToRedis(ctx context.Context, con *redis.Client, vulnerabilities []Vulnerability, ttlSeconds int) error {
	for _, vulnerability := range vulnerabilities {
		cve := vulnerability.CVE

		key := fmt.Sprintf("cve:%s:%s:%s", cve.ID, cve.Package, cve.Version)

		data, err := json.Marshal(cve)
		if err != nil {
			return fmt.Errorf("marshal CVE %s: %w", cve.ID, err)
		}

		if err := con.Set(ctx, key, data, time.Duration(ttlSeconds)*time.Second).Err(); err != nil {
			return fmt.Errorf("save CVE %s: %w", key, err)
		}
	}

	return nil
}

func LoadCVEsFromRedis(ctx context.Context, con *redis.Client) ([]Vulnerability, error) {
	var vulnerabilities []Vulnerability

	var cursor uint64

	for {
		keys, nextCursor, err := con.Scan(ctx, cursor, "cve:*", 100).Result()
		if err != nil {
			return nil, fmt.Errorf("scan CVE keys: %w", err)
		}

		for _, key := range keys {
			data, err := con.Get(ctx, key).Bytes()
			if err != nil {
				return nil, fmt.Errorf("read CVE key %s: %w", key, err)
			}

			var cve CVE
			if err := json.Unmarshal(data, &cve); err != nil {
				return nil, fmt.Errorf("unmarshal CVE key %s: %w", key, err)
			}

			vulnerabilities = append(vulnerabilities, Vulnerability{
				CVE: cve,
			})
		}

		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}

	return vulnerabilities, nil
}
