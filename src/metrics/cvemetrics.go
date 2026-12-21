package metrics

import (
	"context"
	"keepup/src/cve"
	"log"
	"strconv"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

var (
	IDCve        = "id"
	CvePackage   = "package"
	CveVersion   = "version"
	BaseSeverity = "base_severity"
	BaseScore    = "base_score"

	cveMetricDesc = prometheus.NewDesc(
		"cve",
		"CVE vulnerability with CVSS base score.",
		[]string{
			IDCve,
			CvePackage,
			CveVersion,
			BaseSeverity,
			BaseScore,
		}, nil,
	)
)

type CVECollector struct {
	Client  *redis.Client
	Context context.Context
}

func (cc CVECollector) Describe(ch chan<- *prometheus.Desc) {
	prometheus.DescribeByCollect(cc, ch)
}

func (cc CVECollector) Collect(ch chan<- prometheus.Metric) {
	vulnerabilities, err := cve.LoadCVEsFromRedis(cc.Context, cc.Client)
	if err != nil {
		log.Printf("Failed to load CVEs from Redis: %v", err)
		return
	}

	for _, vulnerability := range vulnerabilities {
		ch <- prometheus.MustNewConstMetric(
			cveMetricDesc,
			prometheus.GaugeValue,
			vulnerability.CVE.BaseScore,
			vulnerability.CVE.ID,
			vulnerability.CVE.Package,
			vulnerability.CVE.Version,
			vulnerability.CVE.BaseSeverity,
			strconv.FormatFloat(vulnerability.CVE.BaseScore, 'f', -1, 64),
		)
	}
}
