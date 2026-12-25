package handler

import "strings"

func normalizeTeam(team string) string {
	return strings.ToLower(strings.TrimSpace(team))
}
