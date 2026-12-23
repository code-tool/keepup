package metrics

import (
	"context"
	"keepup/src/handler"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

func TestCVECountCollector(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	con := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	mr.Set("cve_summary:redis:7.4.7", `{"package":"redis","version":"7.4.7","counts":{"critical":1,"high":3}}`)
	mr.Set("cve_summary:nginx:1.27.0", `{"package":"nginx","version":"1.27.0","counts":{}}`)

	for _, ip := range []string{"10.0.0.1", "10.0.0.2"} {
		store(t, ctx, con, handler.PackageVersions{
			DataCenterPkg: "dc", HostIPPkg: ip, Team: "a", Environment: "prod",
			Packages: map[string]handler.PackageDetail{
				"redis":   {CurrentVersion: "7.4", FullVersion: "6:7.4.7-1rl1~bookworm1"},
				"mongodb": {CurrentVersion: "8.3", FullVersion: "8.3.17"},
			},
		})
	}
	nginx := handler.HelmChartData{ChartName: "nginx", ChartVersion: "1.27.0", ChartNamespace: "web"}
	store(t, ctx, con, handler.KubernetesCluster{
		ClusterName: "k", Team: "b", Environment: "non-prod",
		HelmCharts: []handler.HelmChartData{nginx, nginx},
	})

	reg := prometheus.NewRegistry()
	reg.MustRegister(CVECountCollector{
		PackageInfo: &handler.PackageVersionsHandler{PackageVersions: &handler.PackageVersionss{}, Client: con, Context: ctx},
		ClusterInfo: &handler.KubernetesClusterMiddleware{Clusters: &handler.KubernetesClusters{}, Client: con, Context: ctx},
	})

	hostLabels := func(name, version, ip, severity string) map[string]string {
		return map[string]string{"package_name": name, "version": version, "data_center": "dc", "host_ip": ip,
			"team": "a", "environment": "prod", "severity": severity}
	}
	for _, ip := range []string{"10.0.0.1", "10.0.0.2"} {
		for severity, want := range map[string]float64{"critical": 1, "high": 3, "medium": 0, "low": 0, "unknown": 0} {
			got, ok := gauge(t, reg, "package_cve_count", hostLabels("redis", "7.4.7", ip, severity))
			if !ok || got != want {
				t.Errorf("redis on %s, %s = %v (found %v), want %v", ip, severity, got, ok, want)
			}
		}
	}
	if _, ok := gauge(t, reg, "package_cve_count", hostLabels("mongodb", "8.3.17", "10.0.0.1", "critical")); ok {
		t.Error("a version that was not checked must have no series")
	}
	got, ok := gauge(t, reg, "helm_cve_count", map[string]string{"chart_name": "nginx", "version": "1.27.0",
		"cluster_name": "k", "chart_namespace": "web", "team": "b", "environment": "non-prod", "severity": "critical"})
	if !ok || got != 0 {
		t.Errorf("nginx critical = %v (found %v), want 0", got, ok)
	}
}
