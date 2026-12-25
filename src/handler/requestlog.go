package handler

import (
	"fmt"
	"log"
	"net/http"
	"strings"
)

func logRequest(r *http.Request, status int, details string) {
	log.Printf("%s %s status=%d %s xff=%.200q remote=%q user_agent=%.200q", r.Method, r.URL.Path, status, details,
		strings.Join(r.Header.Values("X-Forwarded-For"), ", "), r.RemoteAddr, r.UserAgent())
}

func errorDetails(err error) string {
	return fmt.Sprintf("error=%.200q", err.Error())
}

func (p PackageVersions) logDetails() string {
	return fmt.Sprintf("%steam=%.200q environment=%.200q host_ip=%.200q data_center=%.200q packages=%d",
		teamWarning(p.Team), p.Team, p.Environment, p.HostIPPkg, p.DataCenterPkg, len(p.Packages))
}

func (c KubernetesCluster) logDetails() string {
	return fmt.Sprintf("%steam=%.200q environment=%.200q cluster=%.200q charts=%d",
		teamWarning(c.Team), c.Team, c.Environment, c.ClusterName, len(c.HelmCharts))
}

func teamWarning(team string) string {
	if team = normalizeTeam(team); team == "" || team == "unknown" {
		return "WARNING=no-team "
	}
	return ""
}
