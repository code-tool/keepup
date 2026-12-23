package packagenames

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed default.json
var defaultJSON string

// Names holds the product name in each external source; empty means not tracked there.
type Names struct {
	EOL struct{ Package string }
	CVE struct{ Package string }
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
	return m, nil
}
