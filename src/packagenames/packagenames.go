package packagenames

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
)

//go:embed default.json
var defaultJSON string

var productRe = regexp.MustCompile(`^[^:\s*]+:[^:\s*]+$`)

// Names holds the product names in each external source; empty means not tracked there.
type Names struct {
	EOL struct{ Package string }
	CVE []string // NVD "vendor:product" names
}

type Map map[string]Names

// Parse returns the built-in map when raw is empty.
func Parse(raw string) (Map, error) {
	if raw == "" {
		raw = defaultJSON
	}
	var m Map
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("parse package names: %w", err)
	}
	for name, names := range m {
		for _, product := range names.CVE {
			if !productRe.MatchString(product) {
				return nil, fmt.Errorf("package %s: cve %q must be \"vendor:product\"", name, product)
			}
		}
	}
	return m, nil
}
