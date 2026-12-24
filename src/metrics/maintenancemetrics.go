package metrics

import (
	"keepup/src/handler"
	"keepup/src/portfolio"
	"log"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	fromTeam    = "team"
	fromDefault = "default"

	// agents that don't know their team
	unknownTeam = "unknown"
)

var (
	maintenanceObjectLabels = []string{Team, Environment, "object", "source", "key", "norm"}

	maintenanceObjectsDesc = prometheus.NewDesc(
		"maintenance_objects",
		"Objects behind a maintenance catalog entry",
		maintenanceObjectLabels, nil,
	)
	maintenanceHoursAnnualDesc = prometheus.NewDesc(
		"maintenance_hours_annual",
		"Planned yearly maintenance hours of a catalog entry",
		maintenanceObjectLabels, nil,
	)
	maintenanceCapacityHoursDesc = prometheus.NewDesc(
		"maintenance_capacity_hours",
		"Planned yearly maintenance capacity of a team",
		[]string{Team, "catalog"}, nil,
	)
	maintenanceUncataloguedDesc = prometheus.NewDesc(
		"maintenance_uncatalogued_objects",
		"Inventory objects that match no maintenance norm",
		[]string{Team, Environment, "source", "key"}, nil,
	)
)

type MaintenanceCollector struct {
	Portfolio   *portfolio.Portfolio
	PackageInfo *handler.PackageVersionsHandler
	ClusterInfo *handler.KubernetesClusterMiddleware
}

type inventory map[string]map[portfolio.Key]int

func (i inventory) add(team, environment, source, key string) {
	if team == "" {
		team = unknownTeam
	}
	if i[team] == nil {
		i[team] = make(map[portfolio.Key]int)
	}
	i[team][portfolio.Key{Source: source, Key: key, Environment: environment}]++
}

func (mc MaintenanceCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- maintenanceObjectsDesc
	ch <- maintenanceHoursAnnualDesc
	ch <- maintenanceCapacityHoursDesc
	ch <- maintenanceUncataloguedDesc
}

func (mc MaintenanceCollector) Collect(ch chan<- prometheus.Metric) {
	byTeam, err := mc.countInventory()
	if err != nil {
		log.Printf("Failed to count inventory for maintenance metrics: %v", err)
		return
	}

	for _, team := range mc.Portfolio.Teams {
		ch <- prometheus.MustNewConstMetric(maintenanceCapacityHoursDesc, prometheus.GaugeValue, team.CapacityHours(), team.Team, fromTeam)
		mc.collectTeam(ch, team, byTeam[team.Team])
		delete(byTeam, team.Team)
	}

	defaults := mc.Portfolio.Defaults
	if defaults == nil {
		return
	}
	for name, counts := range byTeam {
		if name != unknownTeam {
			ch <- prometheus.MustNewConstMetric(maintenanceCapacityHoursDesc, prometheus.GaugeValue, defaults.CapacityHours(), name, fromDefault)
		}
		mc.collectTeam(ch, portfolio.Team{Team: name}, counts)
	}
}

func (mc MaintenanceCollector) collectTeam(ch chan<- prometheus.Metric, team portfolio.Team, counts map[portfolio.Key]int) {
	emit := func(obj portfolio.Object, n float64, norm string) {
		labels := []string{team.Team, obj.Environment, obj.Name, obj.Source, obj.Key, norm}
		ch <- prometheus.MustNewConstMetric(maintenanceObjectsDesc, prometheus.GaugeValue, n, labels...)
		ch <- prometheus.MustNewConstMetric(maintenanceHoursAnnualDesc, prometheus.GaugeValue, n*obj.AnnualHoursPerObject(), labels...)
	}

	catalogued := make(map[portfolio.Key]bool)
	for _, obj := range team.Objects {
		if obj.Source == portfolio.SourceStatic {
			emit(obj, *obj.Count, fromTeam)
			continue
		}
		k := portfolio.Key{Source: obj.Source, Key: obj.Key, Environment: obj.Environment}
		catalogued[k] = true
		emit(obj, float64(counts[k]), fromTeam)
	}

	for k, n := range counts {
		if catalogued[k] || team.Excluded[k] {
			continue
		}
		if mc.Portfolio.Defaults != nil {
			if obj, ok := mc.Portfolio.Defaults.Objects[k]; ok {
				emit(obj, float64(n), fromDefault)
				continue
			}
		}
		ch <- prometheus.MustNewConstMetric(maintenanceUncataloguedDesc, prometheus.GaugeValue, float64(n), team.Team, k.Environment, k.Source, k.Key)
	}
}

func (mc MaintenanceCollector) countInventory() (inventory, error) {
	counts := make(inventory)

	hosts, err := mc.PackageInfo.PackageVersions.Scan(mc.PackageInfo.Context, mc.PackageInfo.Client)
	if err != nil {
		return nil, err
	}
	for _, host := range hosts.Items {
		env := inventoryEnvironment(host.Environment)
		for name, details := range host.Packages {
			if details.CurrentVersion != "" && details.CurrentVersion != "unknown" {
				counts.add(host.Team, env, portfolio.SourcePackage, name)
			}
		}
	}

	clusters, err := mc.ClusterInfo.Clusters.ScanClusters(mc.ClusterInfo.Context, mc.ClusterInfo.Client)
	if err != nil {
		return nil, err
	}
	for _, cluster := range clusters.Items {
		env := inventoryEnvironment(cluster.Environment)
		seen := make(map[[2]string]bool)
		for _, chart := range cluster.HelmCharts {
			nsChart := [2]string{chart.ChartName, chart.ChartNamespace}
			if !seen[nsChart] {
				seen[nsChart] = true
				counts.add(cluster.Team, env, portfolio.SourceHelm, chart.ChartName)
			}
		}
	}

	return counts, nil
}

// records stored before the environment field existed
func inventoryEnvironment(env string) string {
	if env == "" {
		return handler.EnvironmentProd
	}
	return env
}
