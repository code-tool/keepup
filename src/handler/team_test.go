package handler

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestInsertNormalizesTeam(t *testing.T) {
	ctx := context.Background()
	con := newTestClient(t)

	packages := &PackageVersionss{Items: make(map[uuid.UUID]PackageVersions)}
	id, err := packages.Insert(PackageVersions{DataCenterPkg: "DC1", HostIPPkg: "10.0.0.1", Team: " TEAM-A "}, ctx, con, noopQuery, 60)
	if err != nil {
		t.Fatal(err)
	}
	host, err := packages.Retrieve(id, ctx, con)
	if err != nil {
		t.Fatal(err)
	}
	if host.Team != "team-a" || host.DataCenterPkg != "DC1" {
		t.Errorf("team = %q, data center = %q", host.Team, host.DataCenterPkg)
	}

	clusters := &KubernetesClusters{Items: make(map[uuid.UUID]KubernetesCluster)}
	id, err = clusters.InsertClusterData(KubernetesCluster{ClusterName: "Main", Team: "Team-A"}, ctx, con, noopQuery, 60)
	if err != nil {
		t.Fatal(err)
	}
	cluster, err := clusters.RetrieveCluster(id, ctx, con)
	if err != nil {
		t.Fatal(err)
	}
	if cluster.Team != "team-a" || cluster.ClusterName != "Main" {
		t.Errorf("team = %q, cluster = %q", cluster.Team, cluster.ClusterName)
	}
}

func TestTeamWarning(t *testing.T) {
	for team, want := range map[string]bool{"": true, " ": true, "unknown": true, "UNKNOWN": true, "Team-A": false} {
		if got := teamWarning(team) != ""; got != want {
			t.Errorf("teamWarning(%q) = %t, want %t", team, got, want)
		}
	}
}
