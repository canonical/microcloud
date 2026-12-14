package main

import (
	"testing"

	microTypes "github.com/canonical/microcluster/v3/microcluster/types"
	"github.com/stretchr/testify/require"

	"github.com/canonical/microcloud/microcloud/api/types"
	"github.com/canonical/microcloud/microcloud/multicast"
	"github.com/canonical/microcloud/microcloud/service"
)

func TestServiceAddPeerServices(t *testing.T) {
	t.Parallel()

	localServices := map[types.ServiceType]string{
		types.MicroCloud: "3.4.0",
		types.LXD:        "6.10",
		types.MicroCeph:  "20.2.1",
		types.MicroOVN:   "26.03",
	}

	statuses := []types.Status{
		{
			Name: "micro01",
			Clusters: map[types.ServiceType][]microTypes.ClusterMember{
				types.MicroCloud: {{Name: "micro01"}},
				types.LXD:        {{Name: "micro01"}},
				types.MicroCeph:  {{Name: "micro01"}},
				types.MicroOVN:   nil, // Installed, not yet initialized.
			},
		},
		{
			Name: "micro04",
			Clusters: map[types.ServiceType][]microTypes.ClusterMember{
				types.MicroCloud: {{Name: "micro01"}},
				types.LXD:        {{Name: "micro01"}},
				types.MicroOVN:   nil, // MicroCeph key absent -> not installed.
			},
		},
	}

	got := serviceAddPeerServices(localServices, statuses)
	require.Equal(t, localServices, got["micro01"])
	require.Equal(t, map[types.ServiceType]string{
		types.MicroCloud: "3.4.0",
		types.LXD:        "6.10",
		types.MicroOVN:   "26.03",
	}, got["micro04"])
}

func TestPendingServicesToAdd(t *testing.T) {
	t.Parallel()

	localServices := map[types.ServiceType]string{
		types.MicroCloud: "3.4.0",
		types.LXD:        "6.10",
		types.MicroCeph:  "20.2.1",
		types.MicroOVN:   "26.03",
	}

	lxdCluster := map[string]string{
		"micro01": "10.0.0.1",
		"micro02": "10.0.0.2",
		"micro04": "10.0.0.4",
	}

	cephCluster := map[string]string{
		"micro01": "10.0.0.1",
		"micro02": "10.0.0.2",
	}

	systems := map[string]InitSystem{
		"micro01": {ServerInfo: multicast.ServerInfo{Name: "micro01", Services: localServices}},
		"micro02": {ServerInfo: multicast.ServerInfo{Name: "micro02", Services: localServices}},
		"micro04": {ServerInfo: multicast.ServerInfo{
			Name: "micro04",
			Services: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.LXD:        "6.10",
				types.MicroOVN:   "26.03",
			},
		}},
	}

	t.Run("Skips MicroCeph when already configured on all MicroCeph-installed members", func(t *testing.T) {
		t.Parallel()

		states := map[string]service.SystemInformation{
			"micro01": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:       lxdCluster,
				types.MicroCeph: cephCluster,
			}},
			"micro02": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:       lxdCluster,
				types.MicroCeph: cephCluster,
			}},
			"micro04": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD: lxdCluster,
			}},
		}

		pending, err := pendingServicesToAdd("micro01", localServices, systems, states)
		require.NoError(t, err)
		require.Equal(t, map[types.ServiceType]string{
			types.MicroOVN: "26.03",
		}, pending)
	})

	t.Run("Returns empty when all installed services are already configured", func(t *testing.T) {
		t.Parallel()

		states := map[string]service.SystemInformation{
			"micro01": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:       lxdCluster,
				types.MicroCeph: cephCluster,
				types.MicroOVN:  lxdCluster,
			}},
			"micro02": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:       lxdCluster,
				types.MicroCeph: cephCluster,
				types.MicroOVN:  lxdCluster,
			}},
			"micro04": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:      lxdCluster,
				types.MicroOVN: lxdCluster,
			}},
		}

		pending, err := pendingServicesToAdd("micro01", localServices, systems, states)
		require.NoError(t, err)
		require.Empty(t, pending)
	})

	t.Run("Adopts pre-existing MicroCeph cluster onto partial MicroCeph members", func(t *testing.T) {
		t.Parallel()

		states := map[string]service.SystemInformation{
			"micro01": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:      lxdCluster,
				types.MicroOVN: lxdCluster,
			}},
			"micro02": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:       lxdCluster,
				types.MicroOVN:  lxdCluster,
				types.MicroCeph: {"micro02": "10.0.0.2", "external-ceph": "10.0.0.9"},
			}},
			"micro04": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD:      lxdCluster,
				types.MicroOVN: lxdCluster,
			}},
		}

		pending, err := pendingServicesToAdd("micro01", localServices, systems, states)
		require.NoError(t, err)
		require.Equal(t, map[types.ServiceType]string{
			types.MicroCeph: "20.2.1",
		}, pending)
	})

	t.Run("Errors when LXD cluster membership does not match", func(t *testing.T) {
		t.Parallel()

		states := map[string]service.SystemInformation{
			"micro01": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD: lxdCluster,
			}},
			"micro04": {ExistingServices: map[types.ServiceType]map[string]string{
				types.LXD: {"micro04": "10.0.0.4"},
			}},
		}

		_, err := pendingServicesToAdd("micro01", localServices, systems, states)
		require.Error(t, err)
		require.ErrorContains(t, err, "LXD cluster")
	})
}
