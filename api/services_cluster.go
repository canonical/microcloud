package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"

	"github.com/canonical/lxd/lxd/util"
	"github.com/canonical/lxd/shared/api"
	"github.com/canonical/lxd/shared/logger"
	cephTypes "github.com/canonical/microceph/microceph/api/types"
	microTypes "github.com/canonical/microcluster/v3/microcluster/types"
	"github.com/gorilla/mux"

	"github.com/canonical/microcloud/microcloud/api/types"
	cloudClient "github.com/canonical/microcloud/microcloud/client"
	"github.com/canonical/microcloud/microcloud/service"
)

// ServicesClusterCmd represents the /1.0/services/cluster/{name} API on MicroCloud.
var ServicesClusterCmd = func(sh *service.Handler) microTypes.Endpoint {
	return microTypes.Endpoint{
		AllowedBeforeInit: true,
		Name:              "services/cluster/{name}",
		Path:              "services/cluster/{name}",

		Delete: microTypes.EndpointAction{Handler: authHandlerMTLS(sh, removeClusterMember)},
	}
}

// removeClusterMember removes the given cluster member from all services that it exists in.
func removeClusterMember(state microTypes.State, r *http.Request) microTypes.Response {
	force := r.URL.Query().Get("force") == "1"
	name, err := url.PathUnescape(mux.Vars(r)["name"])
	if err != nil {
		return microTypes.BadRequest(err)
	}

	supportedServices := map[types.ServiceType]string{
		types.MicroOVN:  MicroOVNDir,
		types.MicroCeph: MicroCephDir,
		types.LXD:       LXDDir,
	}

	existingServices := []types.ServiceType{types.MicroCloud}
	for serviceType, stateDir := range supportedServices {
		if service.Exists(serviceType, stateDir) {
			existingServices = append(existingServices, serviceType)
		}
	}

	addr, _, err := net.SplitHostPort(state.Address().Host)
	if err != nil {
		return microTypes.SmartError(fmt.Errorf("State address %q is invalid: %w", state.Address().String(), err))
	}

	sh, err := service.NewHandler(state.Name(), addr, state.FileSystem().StateDir(), existingServices...)
	if err != nil {
		return microTypes.SmartError(err)
	}

	ceph := sh.Services[types.MicroCeph]
	if ceph == nil {
		cloudMembers, err := sh.Services[types.MicroCloud].ClusterMembers(r.Context())
		if err != nil {
			return microTypes.SmartError(err)
		}

		cephProbe, err := service.NewCephService(state.Name(), addr, state.FileSystem().StateDir())
		if err != nil {
			return microTypes.SmartError(err)
		}

		proxyHost, err := findMicroCephRemovalTarget(r.Context(), state.Name(), name, force, cloudMembers, func(ctx context.Context, peerHost string) (map[string]string, error) {
			return cephProbe.RemoteClusterMembers(ctx, nil, peerHost)
		})
		if err != nil {
			return microTypes.SmartError(err)
		}

		if proxyHost != "" {
			cloudSvc := sh.Services[types.MicroCloud].(*service.CloudService)
			remoteClient, err := cloudSvc.Microcluster().RemoteClient(util.CanonicalNetworkAddress(proxyHost, service.CloudPort))
			if err != nil {
				return microTypes.SmartError(err)
			}

			remoteClient, err = cloudClient.UseAuthProxy(remoteClient, types.MicroCloud, cloudClient.AuthConfig{})
			if err != nil {
				return microTypes.SmartError(err)
			}

			err = cloudClient.DeleteClusterMember(r.Context(), remoteClient, name, force)
			if err != nil {
				return microTypes.SmartError(err)
			}

			return microTypes.EmptySyncResponse
		}
	}

	if ceph != nil {
		// If we got a 503 error back, that means the service is installed, but hasn't been set up yet, so there are no cluster members to remove.
		cluster, err := ceph.ClusterMembers(r.Context())
		if err != nil && !api.StatusErrorCheck(err, http.StatusServiceUnavailable) {
			return microTypes.SmartError(err)
		}

		// We can't remove nodes from a 2 node MicroCeph cluster if that node is still in the monmap,
		// because MicroCeph does not clean it up properly, thus leaving the cluster broken as it tries to reach the removed node.
		if err == nil && len(cluster) == 2 && cluster[name] != "" {
			cephService := ceph.(*service.CephService)

			cephServices, err := cephService.GetServices(r.Context(), "")
			if err != nil {
				return microTypes.SmartError(err)
			}

			for _, service := range cephServices {
				if service.Location == name && service.Service == "mon" {
					return microTypes.SmartError(fmt.Errorf("%q must be removed from the Ceph monmap before it can be removed from MicroCloud", name))
				}
			}
		}
	}

	// Remove the node from services in the following order:
	// 1. Remove from LXD first as it may have storage & networks that depend on the others for cleanup.
	// 2. Remove from MicroCeph and MicroOVN next, concurrently.
	// 3. Remove from MicroCloud last so that if there were any errors causing the other services to fail, MicroCloud will still know about the node.
	var memberExists bool
	err = sh.RunConcurrent(types.LXD, types.MicroCloud, func(s service.Service) error {
		existingMembers, err := s.ClusterMembers(r.Context())
		if err != nil && !api.StatusErrorCheck(err, http.StatusServiceUnavailable) {
			return err
		}

		// If we got a 503 error back, that means the service is installed, but hasn't been set up yet, so there are no cluster members to remove.
		if err != nil {
			return nil
		}

		// The cluster member may not exist for this service if it was removed manually, so skip removal for that service.
		_, ok := existingMembers[name]
		if !ok {
			logger.Warn("Cluster member not found for service", logger.Ctx{"service": s.Type(), "member": name})
			return nil
		}

		if !memberExists && ok {
			memberExists = ok
		}

		if s.Type() == types.MicroCeph {
			cephService := ceph.(*service.CephService)

			disks, err := cephService.GetDisks(r.Context(), "", nil)
			if err != nil {
				return err
			}

			diskCount := 0
			for _, disk := range disks {
				if disk.Location != name {
					diskCount++
				}
			}

			pools, err := cephService.GetPools(r.Context(), "")
			if err != nil {
				return err
			}

			poolsToUpdate := []string{}
			for _, pool := range pools {
				if pool.Size > int64(diskCount) {
					poolsToUpdate = append(poolsToUpdate, pool.Pool)
				}
			}

			// MicroCeph requires to pass an empty string to set the default pool size.
			if len(poolsToUpdate) == 0 {
				poolsToUpdate = []string{""}
			}

			err = cephService.PoolSetReplicationFactor(r.Context(), cephTypes.PoolPut{Pools: poolsToUpdate, Size: int64(diskCount)}, "")
			if err != nil {
				return err
			}
		}

		return s.DeleteClusterMember(r.Context(), name, force)
	})
	if err != nil {
		return microTypes.SmartError(err)
	}

	if !memberExists {
		return microTypes.NotFound(fmt.Errorf("Cluster member %q not found on any service", name))
	}

	return microTypes.EmptySyncResponse
}

// findMicroCephRemovalTarget probes MicroCloud peers for a MicroCeph cluster.
// It returns a MicroCeph peer host to forward removal to when targetName is in MicroCeph,
// an empty string when targetName is not in MicroCeph, or an error if targetName is in MicroCeph
// with no other reachable MicroCeph peer or if membership cannot be determined.
func findMicroCephRemovalTarget(
	ctx context.Context,
	localName string,
	targetName string,
	force bool,
	cloudMembers map[string]string,
	probeCeph func(ctx context.Context, peerAddr string) (map[string]string, error),
) (string, error) {
	var probeErr error

	peerNames := make([]string, 0, len(cloudMembers))
	for peerName := range cloudMembers {
		if peerName == localName || peerName == targetName {
			continue
		}

		peerNames = append(peerNames, peerName)
	}

	sort.Strings(peerNames)

	for _, peerName := range peerNames {
		peerHost, _, err := net.SplitHostPort(cloudMembers[peerName])
		if err != nil {
			peerHost = cloudMembers[peerName]
		}

		cluster, err := probeCeph(ctx, peerHost)
		if err != nil {
			if api.StatusErrorCheck(err, http.StatusNotFound) || api.StatusErrorCheck(err, http.StatusServiceUnavailable) {
				continue
			}

			if probeErr == nil {
				probeErr = err
			}

			continue
		}

		if len(cluster) == 0 {
			continue
		}

		if cluster[targetName] != "" {
			return peerHost, nil
		}

		// Target is confirmed absent from the MicroCeph cluster; remove locally.
		return "", nil
	}

	if probeErr != nil {
		return "", fmt.Errorf("Cannot check MicroCeph membership for %q: no MicroCeph member reachable (%w)", targetName, probeErr)
	}

	// No other MicroCloud peer runs MicroCeph; probe the target itself so MicroCeph
	// removal is not silently skipped when the target is the sole MicroCeph peer.
	targetAddr, ok := cloudMembers[targetName]
	if ok && targetName != localName {
		targetHost, _, err := net.SplitHostPort(targetAddr)
		if err != nil {
			targetHost = targetAddr
		}

		cluster, err := probeCeph(ctx, targetHost)
		if err != nil {
			if !api.StatusErrorCheck(err, http.StatusNotFound) && !api.StatusErrorCheck(err, http.StatusServiceUnavailable) && !force {
				return "", fmt.Errorf("Cannot check MicroCeph membership for %q: no MicroCeph member reachable (%w)", targetName, err)
			}
		} else if cluster[targetName] != "" {
			return "", fmt.Errorf("Cannot remove MicroCeph member %q from %q: no other online MicroCeph member is available", targetName, localName)
		}
	}

	return "", nil
}
