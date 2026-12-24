package framework

import (
	"github.com/canonical/lxd/shared/api"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// NetworkCapabilities reports which managed network types this deployment actually supports.
type NetworkCapabilities struct {
	// OVN reports whether an "UPLINK" physical network exists and is fully Created.
	OVN bool

	// UplinkRoutes reports whether the uplink network has ipv4.routes configured, making an
	// address outside the uplink's own subnet available to child OVN network forwarders and
	// load balancers. This is not configured by a default MicroCloud deployment and must be set
	// up manually (e.g. "lxc network set UPLINK ipv4.routes=<cidr>") on a given test cluster.
	UplinkRoutes bool
}

// networkCapabilities is the cached *NetworkCapabilities returned by GetNetworkCapabilities.
var networkCapabilities *NetworkCapabilities

// GetNetworkCapabilities returns the shared NetworkCapabilities for GetRemoteConnection()'s
// connection, discovering them lazily on first call and reusing the result on every subsequent
// call, since the underlying cluster's hardware/network topology doesn't change mid-suite.
func GetNetworkCapabilities() (NetworkCapabilities, error) {
	if networkCapabilities != nil {
		return *networkCapabilities, nil
	}

	conn, err := GetRemoteConnection()
	if err != nil {
		return NetworkCapabilities{}, err
	}

	caps, err := discoverNetworkCapabilities(conn)
	if err != nil {
		return NetworkCapabilities{}, err
	}

	networkCapabilities = &caps

	return *networkCapabilities, nil
}

// discoverNetworkCapabilities probes conn for what this specific deployment supports.
func discoverNetworkCapabilities(conn *lxd.Connection) (NetworkCapabilities, error) {
	var caps NetworkCapabilities

	uplink, err := lxd.GetUplinkNetwork(conn)
	if err != nil && !api.StatusErrorCheck(err, 404) {
		return caps, err
	}

	if err == nil {
		caps.OVN = uplink.Type == "physical" && uplink.Status == api.NetworkStatusCreated
		caps.UplinkRoutes = uplink.Config["ipv4.routes"] != ""
	}

	return caps, nil
}

// StorageCapabilities reports which storage pools this deployment actually has available.
type StorageCapabilities struct {
	// pools maps the name of every fully-created storage pool to the driver backing it. Pools
	// in any other state are left out: a pool that is still "Pending" on some cluster member
	// cannot hold volumes yet, so for this suite's purposes it does not exist.
	pools map[string]string
}

// HasPool reports whether this deployment has a usable storage pool named name.
func (c StorageCapabilities) HasPool(name string) bool {
	_, ok := c.pools[name]

	return ok
}

// storageCapabilities is the cached *StorageCapabilities returned by GetStorageCapabilities.
var storageCapabilities *StorageCapabilities

// GetStorageCapabilities returns the shared StorageCapabilities for GetRemoteConnection()'s
// connection, discovering them lazily on first call and reusing the result on every subsequent
// call, since the underlying cluster's set of storage pools doesn't change mid-suite.
func GetStorageCapabilities() (StorageCapabilities, error) {
	if storageCapabilities != nil {
		return *storageCapabilities, nil
	}

	conn, err := GetRemoteConnection()
	if err != nil {
		return StorageCapabilities{}, err
	}

	caps, err := discoverStorageCapabilities(conn)
	if err != nil {
		return StorageCapabilities{}, err
	}

	storageCapabilities = &caps

	return *storageCapabilities, nil
}

// discoverStorageCapabilities probes conn for the storage pools this specific deployment has.
func discoverStorageCapabilities(conn *lxd.Connection) (StorageCapabilities, error) {
	pools, err := lxd.GetStoragePools(conn)
	if err != nil {
		return StorageCapabilities{}, err
	}

	caps := StorageCapabilities{pools: make(map[string]string, len(pools))}
	for _, pool := range pools {
		if pool.Status != api.StoragePoolStatusCreated {
			continue
		}

		caps.pools[pool.Name] = pool.Driver
	}

	return caps, nil
}
