package cve

import (
	"context"
	"encoding/json"
	"fmt"
	"keepup/src/handler"
	"keepup/src/packagenames"
	"log"
	"maps"
	"slices"
	"time"

	"github.com/redis/go-redis/v9"
)

type Package struct {
	Package  string
	Products []string
	Versions []string
}

type CVE struct {
	ID           string  `json:"id"`
	Package      string  `json:"package"`
	Version      string  `json:"version"`
	BaseScore    float64 `json:"baseScore"`
	BaseSeverity string  `json:"baseSeverity"`
}

type Vulnerability struct {
	CVE CVE `json:"cve"`
}

// RunCVECollection saves CVEs package by package, so a failed NVD product doesn't lose the others.
func RunCVECollection(ctx context.Context, con *redis.Client, ttlSeconds int, packageNames packagenames.Map) error {
	packages, err := collectPackages(ctx, con, packageNames)
	if err != nil {
		return err
	}

	var failed []string
	for _, pkg := range packages {
		var vulnerabilities []Vulnerability
		for _, product := range pkg.Products {
			cves, err := fetchProductCVEs(ctx, product)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				log.Printf("CVE: %s: %s failed: %v", pkg.Package, product, err)
				failed = append(failed, product)
				continue
			}
			logProduct(product, cves)
			vulnerabilities = append(vulnerabilities, matchVersions(pkg, product, cves)...)
		}

		vulnerabilities = deduplicateVulnerabilities(vulnerabilities)
		if err := saveCVEsToRedis(ctx, con, vulnerabilities, ttlSeconds); err != nil {
			return err
		}
		log.Printf("CVE: %s %v: saved %d CVEs", pkg.Package, pkg.Versions, len(vulnerabilities))
	}

	if len(failed) > 0 {
		return fmt.Errorf("failed NVD products: %v", failed)
	}
	return nil
}

func logProduct(product string, cves []nvdCVE) {
	if len(cves) == 0 {
		log.Printf("CVE: WARNING: NVD has no CVEs for %s, check the name", product)
		return
	}
	newest := ""
	for _, cve := range cves {
		newest = max(newest, cve.Published)
	}
	log.Printf("CVE: %s: %d CVEs in NVD, newest published %s", product, len(cves), newest)
}

func matchVersions(pkg Package, product string, cves []nvdCVE) []Vulnerability {
	var vulnerabilities []Vulnerability
	for _, cve := range cves {
		score, severity, _ := selectCVSSMetric(cve.Metrics)
		for _, version := range pkg.Versions {
			if cve.affects(product, version) {
				vulnerabilities = append(vulnerabilities, Vulnerability{CVE: CVE{
					ID:           cve.ID,
					Package:      pkg.Package,
					Version:      version,
					BaseScore:    score,
					BaseSeverity: severity,
				}})
			}
		}
	}
	return vulnerabilities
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
	add := func(name, version string) {
		if name == "" || version == "" {
			return
		}
		if versionsByPackage[name] == nil {
			versionsByPackage[name] = make(map[string]bool)
		}
		versionsByPackage[name][version] = true
	}
	for _, host := range hosts.Items {
		for name, detail := range host.Packages {
			add(name, upstreamVersion(detail.FullVersion))
		}
	}
	for _, cluster := range clusters.Items {
		for _, chart := range cluster.HelmCharts {
			add(chart.ChartName, cleanVersion(chart.ChartVersion))
		}
	}

	result := make([]Package, 0, len(versionsByPackage))
	for _, name := range slices.Sorted(maps.Keys(versionsByPackage)) {
		names, exists := packageNames[name]
		if !exists {
			log.Printf("CVE: %s skipping because absent in map", name)
			continue
		}
		if len(names.CVE) == 0 {
			continue
		}
		result = append(result, Package{
			Package:  name,
			Products: names.CVE,
			Versions: slices.Sorted(maps.Keys(versionsByPackage[name])),
		})
	}
	return result, nil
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
