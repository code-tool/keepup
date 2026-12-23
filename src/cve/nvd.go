package cve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const nvdMaxAttempts = 3

var (
	nvdBaseURL = "https://services.nvd.nist.gov/rest/json/cves/2.0"
	// NVD allows 5 requests per 30 seconds without an API key.
	nvdRequestInterval = 6 * time.Second
	nvdRetryDelay      = 30 * time.Second
	nvdClient          = &http.Client{Timeout: 60 * time.Second}
)

type CVSSMetric struct {
	Type         string `json:"type"`
	BaseSeverity string `json:"baseSeverity"`
	CVSSData     struct {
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

type nvdCVE struct {
	ID             string     `json:"id"`
	Published      string     `json:"published"`
	Metrics        CVEMetrics `json:"metrics"`
	Configurations []struct {
		Nodes []struct {
			CPEMatch []cpeMatch `json:"cpeMatch"`
		} `json:"nodes"`
	} `json:"configurations"`
}

type nvdPage struct {
	TotalResults    int `json:"totalResults"`
	Vulnerabilities []struct {
		CVE nvdCVE `json:"cve"`
	} `json:"vulnerabilities"`
}

type HTTPStatusError struct {
	StatusCode int
	Status     string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("NVD API returned status: %s", e.Status)
}

func (c nvdCVE) affects(product, version string) bool {
	for _, configuration := range c.Configurations {
		for _, node := range configuration.Nodes {
			for _, match := range node.CPEMatch {
				if match.affects(product, version) {
					return true
				}
			}
		}
	}
	return false
}

// fetchProductCVEs returns all CVEs of the product ("vendor:product"), whatever the version.
// Filtering by version on the NVD side is unreliable: virtualMatchString misses affected versions.
func fetchProductCVEs(ctx context.Context, product string) ([]nvdCVE, error) {
	var cves []nvdCVE
	for {
		page, err := fetchPageWithRetry(ctx, product, len(cves))
		if err != nil {
			return nil, err
		}
		for _, item := range page.Vulnerabilities {
			cves = append(cves, item.CVE)
		}
		if len(cves) >= page.TotalResults {
			return cves, nil
		}
		if len(page.Vulnerabilities) == 0 {
			return nil, fmt.Errorf("NVD returned %d of %d CVEs", len(cves), page.TotalResults)
		}
	}
}

func fetchPageWithRetry(ctx context.Context, product string, startIndex int) (nvdPage, error) {
	for attempt := 1; ; attempt++ {
		page, err := fetchPage(ctx, product, startIndex)
		if err == nil {
			return page, sleep(ctx, nvdRequestInterval)
		}
		if attempt == nvdMaxAttempts || !isRetryableError(err) {
			return nvdPage{}, err
		}
		log.Printf("CVE: %s: attempt %d/%d failed: %v, retrying in %s", product, attempt, nvdMaxAttempts, err, nvdRetryDelay)
		if err := sleep(ctx, nvdRetryDelay); err != nil {
			return nvdPage{}, err
		}
	}
}

func fetchPage(ctx context.Context, product string, startIndex int) (nvdPage, error) {
	query := url.Values{
		"virtualMatchString": {"cpe:2.3:a:" + product},
		"startIndex":         {strconv.Itoa(startIndex)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, nvdBaseURL+"?"+query.Encode(), nil)
	if err != nil {
		return nvdPage{}, err
	}
	resp, err := nvdClient.Do(req)
	if err != nil {
		return nvdPage{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nvdPage{}, &HTTPStatusError{StatusCode: resp.StatusCode, Status: resp.Status}
	}

	var page nvdPage
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return nvdPage{}, fmt.Errorf("decode NVD response: %w", err)
	}
	return page, nil
}

func isRetryableError(err error) bool {
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) {
		// NVD answers 403 as well as 429 when the rate limit is exceeded.
		return httpErr.StatusCode == http.StatusForbidden ||
			httpErr.StatusCode == http.StatusTooManyRequests ||
			httpErr.StatusCode >= 500 && httpErr.StatusCode <= 599
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.ErrUnexpectedEOF)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// selectCVSSMetric prefers Primary metrics, then newer CVSS versions.
func selectCVSSMetric(metrics CVEMetrics) (float64, string, bool) {
	for _, metricType := range []string{"Primary", "Secondary"} {
		for _, versionMetrics := range [][]CVSSMetric{
			metrics.CVSSMetricV40, metrics.CVSSMetricV31, metrics.CVSSMetricV30, metrics.CVSSMetricV2,
		} {
			for _, metric := range versionMetrics {
				if metric.Type != metricType {
					continue
				}
				// Only CVSS 2.0 has the severity outside cvssData.
				severity := metric.BaseSeverity
				if severity == "" {
					severity = metric.CVSSData.BaseSeverity
				}
				return metric.CVSSData.BaseScore, severity, true
			}
		}
	}
	return 0, "", false
}
