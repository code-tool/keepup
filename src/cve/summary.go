package cve

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const unknownSeverity = "unknown"

var Severities = []string{"critical", "high", "medium", "low", unknownSeverity}

// Summary exists only for versions checked against all their NVD products,
// so a missing summary means "not checked" rather than "no CVEs".
type Summary struct {
	Package string         `json:"package"`
	Version string         `json:"version"`
	Counts  map[string]int `json:"counts"`
}

func saveSummaries(ctx context.Context, con *redis.Client, pkg Package, vulnerabilities []Vulnerability, ttlSeconds int) error {
	for _, version := range pkg.Versions {
		counts := make(map[string]int)
		for _, vulnerability := range vulnerabilities {
			if vulnerability.CVE.Version != version {
				continue
			}
			severity := strings.ToLower(vulnerability.CVE.BaseSeverity)
			if !slices.Contains(Severities, severity) {
				severity = unknownSeverity
			}
			counts[severity]++
		}

		data, err := json.Marshal(Summary{Package: pkg.Package, Version: version, Counts: counts})
		if err != nil {
			return fmt.Errorf("marshal CVE summary: %w", err)
		}
		key := fmt.Sprintf("cve_summary:%s:%s", pkg.Package, version)
		if err := con.Set(ctx, key, data, time.Duration(ttlSeconds)*time.Second).Err(); err != nil {
			return fmt.Errorf("save %s: %w", key, err)
		}
	}
	return nil
}

func LoadSummaries(ctx context.Context, con *redis.Client) ([]Summary, error) {
	return loadJSON[Summary](ctx, con, "cve_summary:*")
}
