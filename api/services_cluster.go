package api

import (
	"fmt"
	"net"
	"net/http"
	"net/url"

	"github.com/canonical/lxd/shared/api"
	"github.com/canonical/lxd/shared/logger"
	cephTypes "github.com/canonical/microceph/microceph/api/types"
	microTypes "github.com/canonical/microcluster/v3/microcluster/types"
	"github.com/gorilla/mux"

	"github.com/canonical/microcloud/microcloud/api/types"
	"github.com/canonical/microcloud/microcloud/service"
)

// defaultCephPoolSize is Ceph's default osd_pool_default_size.
const defaultCephPoolSize int64 = 3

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

			pools, err := cephService.GetPools(r.Context(), "")
			if err != nil {
				return err
			}

			poolUpdate := cephPoolReplicationUpdate(disks, pools, name)
			if poolUpdate != nil {
				err = cephService.PoolSetReplicationFactor(r.Context(), *poolUpdate, "")
				if err != nil {
					return err
				}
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

// cephPoolReplicationUpdate determines whether Ceph pool replication factors need to be lowered
// before removing memberName. It returns nil when the remaining OSDs already satisfy all pools
// and osd_pool_default_size should be preserved.
func cephPoolReplicationUpdate(disks cephTypes.Disks, pools []cephTypes.Pool, memberName string) *cephTypes.PoolPut {
	var diskCount int64
	for _, disk := range disks {
		if disk.Location != memberName {
			diskCount++
		}
	}

	if diskCount == 0 {
		return nil
	}

	poolsToUpdate := []string{}
	for _, pool := range pools {
		if pool.Size > diskCount {
			poolsToUpdate = append(poolsToUpdate, pool.Pool)
		}
	}

	if len(poolsToUpdate) > 0 {
		return &cephTypes.PoolPut{
			Pools: poolsToUpdate,
			Size:  diskCount,
		}
	}

	// If the remaining OSDs drop below Ceph's default replication factor and no pool update
	// already lowered it, pass an empty pool name so MicroCeph lowers osd_pool_default_size.
	if diskCount < defaultCephPoolSize {
		return &cephTypes.PoolPut{
			Pools: []string{""},
			Size:  diskCount,
		}
	}

	return nil
}
