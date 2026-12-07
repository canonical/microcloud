package framework

import (
	"github.com/canonical/lxd/shared/api"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// NetworkCapabilities reports which managed network types this deployment actually supports.
type NetworkCapabilities struct {
	// OVN reports whether an "UPLINK" physical network exists and is fully Created.
	OVN bool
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
	}

	return caps, nil
}
