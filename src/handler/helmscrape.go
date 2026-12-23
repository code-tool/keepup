package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type KubernetesCluster struct {
	ID          uuid.UUID       `json:"id"`
	ClusterName string          `json:"cluster_name"` // Default value from scraper: minikube
	KubeVersion string          `json:"kube_version"`
	Team        string          `json:"team"`
	Environment string          `json:"environment"`
	HelmCharts  []HelmChartData `json:"helm_charts"`
	UpdatedAt   string          `json:"updated_at"`
}

type HelmChartData struct {
	ChartName           string `json:"chart_name"`
	ChartVersion        string `json:"version"`
	ChartNamespace      string `json:"namespace"`
	ChartVersionEoF     string `json:"current_version_eof"`
	ChartNewestVersion  string `json:"newest_version"`
	ChartVersionExpired bool   `json:"expired"`
}

type KubernetesClusters struct {
	Items map[uuid.UUID]KubernetesCluster
}

var (
	ErrClusterInsertFailed  = errors.New("Cluster insert failed")
	ErrClusterMarshalFailed = errors.New("Cluster marshal failed")
	ErrClusterNotFound      = errors.New("Cluster ID not found")
)

func (c *KubernetesClusters) InsertClusterData(
	cluster KubernetesCluster,
	ctx context.Context,
	con *redis.Client,
	queryFunc func(name, version string) (string, string, error),
	ttl int,
) (uuid.UUID, error) {

	env, err := normalizeEnvironment(cluster.Environment)
	if err != nil {
		return uuid.Nil, err
	}
	cluster.Environment = env

	updatedHelmCharts := make([]HelmChartData, 0, len(cluster.HelmCharts))

	for _, helmChart := range cluster.HelmCharts {
		// Charts without a known version are still part of the inventory, just without EOL data.
		if helmChart.ChartVersion == "unknown" || helmChart.ChartVersion == "" {
			updatedHelmCharts = append(updatedHelmCharts, HelmChartData{
				ChartName:           helmChart.ChartName,
				ChartVersion:        helmChart.ChartVersion,
				ChartNamespace:      helmChart.ChartNamespace,
				ChartVersionEoF:     "false",
				ChartNewestVersion:  "unknown",
				ChartVersionExpired: false,
			})
			continue
		}

		latestVersion, eolDate, err := queryFunc(helmChart.ChartName, helmChart.ChartVersion)
		if err != nil {
			log.Printf("Failed to query EOL for Helm chart %s: %v", helmChart.ChartName, err)
			latestVersion = "unknown"
		} else {
			latestVersion = extractMajorMinor(latestVersion)
		}

		if eolDate == "" {
			eolDate = "false"
		}

		expired := isEOLReached(eolDate, time.Now())

		updatedHelmCharts = append(updatedHelmCharts, HelmChartData{
			ChartName:           helmChart.ChartName,
			ChartVersion:        helmChart.ChartVersion,
			ChartNamespace:      helmChart.ChartNamespace,
			ChartVersionEoF:     eolDate,
			ChartNewestVersion:  latestVersion,
			ChartVersionExpired: expired,
		})
	}

	cluster.HelmCharts = updatedHelmCharts

	cluster.ID = UUIDFromClusterName(cluster.ClusterName)
	cluster.UpdatedAt = fmt.Sprint(time.Now().Unix())

	data, err := json.Marshal(cluster)
	if err != nil {
		return cluster.ID, ErrClusterMarshalFailed
	}

	_, err = con.Set(ctx, fmt.Sprint(cluster.ID), data, time.Duration(ttl)*time.Second).Result()
	if err != nil {
		return cluster.ID, ErrClusterInsertFailed
	}

	log.Printf("Cluster %s stored with ID: %s", cluster.ClusterName, cluster.ID)
	return cluster.ID, nil
}

func (c *KubernetesClusters) RetrieveCluster(id uuid.UUID, ctx context.Context, con *redis.Client) (KubernetesCluster, error) {
	data, err := con.Get(ctx, fmt.Sprint(id)).Result()
	if err != nil {
		return KubernetesCluster{}, ErrClusterNotFound
	}

	var cluster KubernetesCluster
	if err := json.Unmarshal([]byte(data), &cluster); err != nil {
		return KubernetesCluster{}, ErrClusterMarshalFailed
	}
	return cluster, nil
}

func (c *KubernetesClusters) ScanClusters(ctx context.Context, con *redis.Client) (KubernetesClusters, error) {
	clusters := KubernetesClusters{
		Items: make(map[uuid.UUID]KubernetesCluster),
	}

	var uids []uuid.UUID
	var keys []string
	iter := con.Scan(ctx, 0, "*", 0).Iterator()
	for iter.Next(ctx) {
		uid, err := uuid.Parse(iter.Val())
		if err != nil {
			if iter.Val() != eolCacheKey && !strings.HasPrefix(iter.Val(), "cve:") && !strings.HasPrefix(iter.Val(), "cve_summary:") {
				log.Printf("Cannot parse UUID: %s, %v", iter.Val(), err)
			}
			continue
		}
		uids = append(uids, uid)
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil {
		log.Printf("Error scanning clusters: %v", err)
		return clusters, err
	}
	if len(keys) == 0 {
		return clusters, nil
	}

	values, err := con.MGet(ctx, keys...).Result()
	if err != nil {
		log.Printf("Error fetching clusters: %v", err)
		return clusters, err
	}
	for i, val := range values {
		if val == nil {
			// Key expired between SCAN and MGET.
			continue
		}
		str, ok := val.(string)
		if !ok {
			log.Printf("Unexpected value type for key %s", keys[i])
			continue
		}
		var cluster KubernetesCluster
		if err := json.Unmarshal([]byte(str), &cluster); err != nil {
			log.Printf("Can't unmarshal cluster %s: %v", keys[i], err)
			continue
		}
		clusters.Items[uids[i]] = cluster
	}

	return clusters, nil
}

// TODO
// Add more uniqe values to identife entity. To prevent names overlaping for different projects.
func UUIDFromClusterName(clusterName string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceDNS, []byte(clusterName))
}
