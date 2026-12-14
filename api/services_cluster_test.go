package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/canonical/lxd/shared/api"
	"github.com/stretchr/testify/require"
)

func TestFindMicroCephRemovalTarget(t *testing.T) {
	t.Parallel()

	members := map[string]string{
		"ceph1": "10.0.0.1:9443",
		"ceph2": "10.0.0.2:9443",
		"comp1": "10.0.0.3:9443",
		"comp2": "10.0.0.4:9443",
	}

	t.Run("Forwards removal of a MicroCeph member to another MicroCeph peer", func(t *testing.T) {
		t.Parallel()

		probe := func(ctx context.Context, addr string) (map[string]string, error) {
			if addr == "10.0.0.2" {
				return map[string]string{"ceph1": "10.0.0.1:7443", "ceph2": "10.0.0.2:7443"}, nil
			}

			return nil, api.StatusErrorf(http.StatusNotFound, "socket not found")
		}

		target, err := findMicroCephRemovalTarget(context.Background(), "comp1", "ceph1", false, members, probe)
		require.NoError(t, err)
		require.Equal(t, "10.0.0.2", target)
	})

	t.Run("Removes non-MicroCeph member locally once confirmed absent from MicroCeph", func(t *testing.T) {
		t.Parallel()

		probe := func(ctx context.Context, addr string) (map[string]string, error) {
			if addr == "10.0.0.1" {
				return map[string]string{"ceph1": "10.0.0.1:7443", "ceph2": "10.0.0.2:7443"}, nil
			}

			return nil, api.StatusErrorf(http.StatusNotFound, "socket not found")
		}

		target, err := findMicroCephRemovalTarget(context.Background(), "comp1", "comp2", false, members, probe)
		require.NoError(t, err)
		require.Empty(t, target)
	})

	t.Run("Removes locally when no peer runs MicroCeph", func(t *testing.T) {
		t.Parallel()

		probe := func(ctx context.Context, addr string) (map[string]string, error) {
			return nil, api.StatusErrorf(http.StatusNotFound, "socket not found")
		}

		target, err := findMicroCephRemovalTarget(context.Background(), "comp1", "comp2", false, members, probe)
		require.NoError(t, err)
		require.Empty(t, target)
	})

	t.Run("Errors when peers fail and no MicroCeph member is reachable", func(t *testing.T) {
		t.Parallel()

		probe := func(ctx context.Context, addr string) (map[string]string, error) {
			return nil, errors.New("connection refused")
		}

		_, err := findMicroCephRemovalTarget(context.Background(), "comp1", "ceph1", false, members, probe)
		require.Error(t, err)
		require.ErrorContains(t, err, `Cannot check MicroCeph membership for "ceph1": no MicroCeph member reachable`)
	})

	t.Run("Succeeds using a healthy MicroCeph peer even if another peer is offline", func(t *testing.T) {
		t.Parallel()

		probe := func(ctx context.Context, addr string) (map[string]string, error) {
			if addr == "10.0.0.1" {
				return nil, errors.New("connection refused")
			}

			if addr == "10.0.0.2" {
				return map[string]string{"ceph1": "10.0.0.1:7443", "ceph2": "10.0.0.2:7443"}, nil
			}

			return nil, api.StatusErrorf(http.StatusNotFound, "socket not found")
		}

		target, err := findMicroCephRemovalTarget(context.Background(), "comp1", "ceph1", false, members, probe)
		require.NoError(t, err)
		require.Equal(t, "10.0.0.2", target)
	})

	t.Run("Errors when target is the sole MicroCeph peer in a two-member cluster", func(t *testing.T) {
		t.Parallel()

		twoNode := map[string]string{
			"ceph1": "10.0.0.1:9443",
			"comp1": "10.0.0.3:9443",
		}

		probe := func(ctx context.Context, addr string) (map[string]string, error) {
			if addr == "10.0.0.1" {
				return map[string]string{"ceph1": "10.0.0.1:7443"}, nil
			}

			return nil, api.StatusErrorf(http.StatusNotFound, "socket not found")
		}

		_, err := findMicroCephRemovalTarget(context.Background(), "comp1", "ceph1", false, twoNode, probe)
		require.Error(t, err)
		require.ErrorContains(t, err, `Cannot remove MicroCeph member "ceph1" from "comp1": no other online MicroCeph member is available`)
	})

	t.Run("Allows forced local removal of an unreachable peer in a two-member cluster without MicroCeph", func(t *testing.T) {
		t.Parallel()

		twoNode := map[string]string{
			"comp1": "10.0.0.3:9443",
			"comp2": "10.0.0.4:9443",
		}

		probe := func(ctx context.Context, addr string) (map[string]string, error) {
			return nil, errors.New("connection refused")
		}

		_, err := findMicroCephRemovalTarget(context.Background(), "comp1", "comp2", false, twoNode, probe)
		require.Error(t, err)
		require.ErrorContains(t, err, `Cannot check MicroCeph membership for "comp2": no MicroCeph member reachable`)

		target, err := findMicroCephRemovalTarget(context.Background(), "comp1", "comp2", true, twoNode, probe)
		require.NoError(t, err)
		require.Empty(t, target)
	})
}
