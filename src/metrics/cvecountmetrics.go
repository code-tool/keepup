package metrics

import (
	"keepup/src/cve"
	"keepup/src/handler"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	packageCVECountDesc = prometheus.NewDesc(
		"package_cve_count",
		"Known CVEs of a package installed on a host, by severity. Absent if the version was not checked.",
		[]string{PackageName, CveVersion, DataCenterpkg, HostIPpkg, Team, Environment, "severity"}, nil,
	)
	helmCVECountDesc = prometheus.NewDesc(
		"helm_cve_count",
		"Known CVEs of an application running in a cluster namespace, by severity. Absent if the version was not checked.",
		[]string{ChartName, CveVersion, ClusterName, ChartNamespace, Team, Environment, "severity"}, nil,
	)
)

type CVECountCollector struct {
	PackageInfo *handler.PackageVersionsHandler
	ClusterInfo *handler.KubernetesClusterMiddleware
}

type packageVersion struct {
	name, version string
}

func (cc CVECountCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- packageCVECountDesc
	ch <- helmCVECountDesc
}

func (cc CVECountCollector) Collect(ch chan<- prometheus.Metric) {
	summaries, err := cve.LoadSummaries(cc.PackageInfo.Context, cc.PackageInfo.Client)
	if err != nil {
		log.Printf("Failed to load CVE summaries: %v", err)
		return
	}
	if len(summaries) == 0 {
		return
	}
	counts := make(map[packageVersion]map[string]int, len(summaries))
	for _, summary := range summaries {
		counts[packageVersion{summary.Package, summary.Version}] = summary.Counts
	}

	cc.collectPackages(ch, counts)
	cc.collectCharts(ch, counts)
}

func (cc CVECountCollector) collectPackages(ch chan<- prometheus.Metric, counts map[packageVersion]map[string]int) {
	hosts, err := cc.PackageInfo.PackageVersions.Scan(cc.PackageInfo.Context, cc.PackageInfo.Client)
	if err != nil {
		log.Printf("Failed to scan package versions for CVE counts: %v", err)
		return
	}
	for _, host := range hosts.Items {
		for name, detail := range host.Packages {
			version := cve.UpstreamVersion(detail.FullVersion)
			if bySeverity, checked := counts[packageVersion{name, version}]; checked {
				sendCVECounts(ch, packageCVECountDesc, bySeverity,
					name, version, host.DataCenterPkg, host.HostIPPkg, host.Team, host.Environment)
			}
		}
	}
}

func (cc CVECountCollector) collectCharts(ch chan<- prometheus.Metric, counts map[packageVersion]map[string]int) {
	clusters, err := cc.ClusterInfo.Clusters.ScanClusters(cc.ClusterInfo.Context, cc.ClusterInfo.Client)
	if err != nil {
		log.Printf("Failed to scan clusters for CVE counts: %v", err)
		return
	}
	for _, cluster := range clusters.Items {
		// A repeated series would fail the whole scrape.
		type chartKey struct{ name, version, namespace string }
		sent := make(map[chartKey]bool)
		for _, chart := range cluster.HelmCharts {
			key := chartKey{chart.ChartName, cve.CleanVersion(chart.ChartVersion), chart.ChartNamespace}
			bySeverity, checked := counts[packageVersion{key.name, key.version}]
			if !checked || sent[key] {
				continue
			}
			sent[key] = true
			sendCVECounts(ch, helmCVECountDesc, bySeverity,
				key.name, key.version, cluster.ClusterName, key.namespace, cluster.Team, cluster.Environment)
		}
	}
}

func sendCVECounts(ch chan<- prometheus.Metric, desc *prometheus.Desc, bySeverity map[string]int, labels ...string) {
	for _, severity := range cve.Severities {
		values := append(append([]string{}, labels...), severity)
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, float64(bySeverity[severity]), values...)
	}
}
