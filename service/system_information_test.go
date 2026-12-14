package service

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"testing"

	"github.com/canonical/lxd/shared/api"
	"github.com/stretchr/testify/require"

	"github.com/canonical/microcloud/microcloud/api/types"
	"github.com/canonical/microcloud/microcloud/multicast"
)

type stubClusterService struct {
	Service

	serviceType types.ServiceType
	members     map[string]string
	err         error
	remoteCalls int
}

func (s *stubClusterService) Type() types.ServiceType {
	return s.serviceType
}

func (s *stubClusterService) ClusterMembers(ctx context.Context) (map[string]string, error) {
	if s.err != nil {
		return nil, s.err
	}

	return s.members, nil
}

func (s *stubClusterService) RemoteClusterMembers(ctx context.Context, cert *x509.Certificate, address string) (map[string]string, error) {
	s.remoteCalls++
	if s.err != nil {
		return nil, s.err
	}

	return s.members, nil
}

func TestGetExistingClusters(t *testing.T) {
	t.Parallel()

	t.Run("Skips remote service absent from ServerInfo.Services", func(t *testing.T) {
		t.Parallel()

		ceph := &stubClusterService{
			serviceType: types.MicroCeph,
			err:         errors.New("should not be queried"),
		}

		lxdSvc := &stubClusterService{
			serviceType: types.LXD,
			err:         api.StatusErrorf(http.StatusServiceUnavailable, "uninitialized"),
		}

		h := &Handler{
			Name: "node-1",
			Services: map[types.ServiceType]Service{
				types.LXD:       lxdSvc,
				types.MicroCeph: ceph,
			},
		}

		info := multicast.ServerInfo{
			Name:    "node-2",
			Address: "10.0.0.2",
			Services: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.LXD:        "6.10",
			},
		}

		clusters, err := h.GetExistingClusters(context.Background(), info)
		require.NoError(t, err)
		require.Equal(t, 0, ceph.remoteCalls)
		require.Equal(t, 1, lxdSvc.remoteCalls)
		require.Empty(t, clusters[types.MicroCeph])
	})

	t.Run("Tolerates HTTP 404 on optional services when Services map is empty", func(t *testing.T) {
		t.Parallel()

		ceph := &stubClusterService{
			serviceType: types.MicroCeph,
			err:         api.StatusErrorf(http.StatusNotFound, "socket not found"),
		}

		lxdSvc := &stubClusterService{
			serviceType: types.LXD,
			members:     map[string]string{"node-1": "10.0.0.1:8443"},
		}

		h := &Handler{
			Name: "node-1",
			Services: map[types.ServiceType]Service{
				types.LXD:       lxdSvc,
				types.MicroCeph: ceph,
			},
		}

		clusters, err := h.GetExistingClusters(context.Background(), multicast.ServerInfo{Name: "node-2", Address: "10.0.0.2"})
		require.NoError(t, err)
		require.Equal(t, map[string]string{"node-1": "10.0.0.1"}, clusters[types.LXD])
		require.Nil(t, clusters[types.MicroCeph])
	})

	t.Run("Fails on HTTP 404 for required LXD service", func(t *testing.T) {
		t.Parallel()

		lxdSvc := &stubClusterService{
			serviceType: types.LXD,
			err:         api.StatusErrorf(http.StatusNotFound, "socket not found"),
		}

		h := &Handler{
			Name:     "node-1",
			Services: map[types.ServiceType]Service{types.LXD: lxdSvc},
		}

		_, err := h.GetExistingClusters(context.Background(), multicast.ServerInfo{Name: "node-2", Address: "10.0.0.2"})
		require.Error(t, err)
		require.ErrorContains(t, err, "Failed to reach LXD")
	})

	t.Run("Fails on non-404 error for MicroCeph", func(t *testing.T) {
		t.Parallel()

		ceph := &stubClusterService{
			serviceType: types.MicroCeph,
			err:         api.StatusErrorf(http.StatusInternalServerError, "daemon error"),
		}

		h := &Handler{
			Name:     "node-1",
			Services: map[types.ServiceType]Service{types.MicroCeph: ceph},
		}

		_, err := h.GetExistingClusters(context.Background(), multicast.ServerInfo{Name: "node-2", Address: "10.0.0.2"})
		require.Error(t, err)
		require.ErrorContains(t, err, "Failed to reach MicroCeph")
	})
}
