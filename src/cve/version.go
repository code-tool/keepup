package cve

import (
	"log"
	"regexp"
	"strconv"
	"strings"
)

var (
	versionRe      = regexp.MustCompile(`^v?(\d+(?:\.\d+)*)((?:-\d+)*)`)
	exactVersionRe = regexp.MustCompile(`^v?\d+(?:\.\d+)*(?:-\d+)*$`)
	dateRe         = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
	numberRe       = regexp.MustCompile(`\d+`)
)

// UpstreamVersion strips the Debian epoch and revision: "1:8.4.5-5-1.bookworm" -> "8.4.5-5".
func UpstreamVersion(debVersion string) string {
	if _, rest, found := strings.Cut(debVersion, ":"); found {
		debVersion = rest
	}
	if i := strings.LastIndex(debVersion, "-"); i >= 0 {
		debVersion = debVersion[:i]
	}
	return CleanVersion(debVersion)
}

// CleanVersion returns the leading numeric part, or "" if there is none.
func CleanVersion(version string) string {
	return strings.TrimPrefix(versionRe.FindString(version), "v")
}

// compareVersions reports false when the bound is not a version: NVD has ranges that end with a date.
func compareVersions(version, bound string) (int, bool) {
	v, b := versionRe.FindStringSubmatch(version), versionRe.FindStringSubmatch(bound)
	if v == nil || b == nil || dateRe.MatchString(bound) {
		return 0, false
	}
	result := compareNumbers(v[1], b[1])
	// "8.4.5-5" is a rebuild of "8.4.5", so the suffix counts only when the bound has one.
	if result == 0 && b[2] != "" {
		result = compareNumbers(v[2], b[2])
	}
	return result, true
}

func compareNumbers(a, b string) int {
	x, y := numberRe.FindAllString(a, -1), numberRe.FindAllString(b, -1)
	for i := 0; i < max(len(x), len(y)); i++ {
		var m, n int
		if i < len(x) {
			m, _ = strconv.Atoi(x[i])
		}
		if i < len(y) {
			n, _ = strconv.Atoi(y[i])
		}
		if m != n {
			if m < n {
				return -1
			}
			return 1
		}
	}
	return 0
}

type cpeMatch struct {
	Vulnerable            bool   `json:"vulnerable"`
	Criteria              string `json:"criteria"`
	VersionStartIncluding string `json:"versionStartIncluding"`
	VersionStartExcluding string `json:"versionStartExcluding"`
	VersionEndIncluding   string `json:"versionEndIncluding"`
	VersionEndExcluding   string `json:"versionEndExcluding"`
}

// affects reports whether the version of the product ("vendor:product") is vulnerable.
func (m cpeMatch) affects(product, version string) bool {
	// cpe:2.3:part:vendor:product:version:update:...
	fields := splitCPE(m.Criteria)
	if !m.Vulnerable || len(fields) < 7 || fields[3]+":"+fields[4] != product {
		return false
	}

	if exact := fields[5]; exact != "*" {
		if !exactVersionRe.MatchString(exact) || (fields[6] != "*" && fields[6] != "-") {
			return false
		}
		result, ok := compareVersions(version, exact)
		return ok && result == 0
	}

	for _, limit := range []struct {
		bound   string
		allowed func(int) bool
	}{
		{m.VersionStartIncluding, func(c int) bool { return c >= 0 }},
		{m.VersionStartExcluding, func(c int) bool { return c > 0 }},
		{m.VersionEndIncluding, func(c int) bool { return c <= 0 }},
		{m.VersionEndExcluding, func(c int) bool { return c < 0 }},
	} {
		if limit.bound == "" {
			continue
		}
		result, ok := compareVersions(version, limit.bound)
		if !ok {
			log.Printf("CVE: %s: skipping range with bound %q, not a version", product, limit.bound)
			return false
		}
		if !limit.allowed(result) {
			return false
		}
	}
	return true
}

func splitCPE(cpe string) []string {
	const escapedColon = "\x00"
	fields := strings.Split(strings.ReplaceAll(cpe, `\:`, escapedColon), ":")
	for i, field := range fields {
		fields[i] = strings.ReplaceAll(strings.ReplaceAll(field, escapedColon, ":"), `\`, "")
	}
	return fields
}
