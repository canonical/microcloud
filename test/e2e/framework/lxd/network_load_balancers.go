package lxd

import (
	"fmt"

	"github.com/canonical/lxd/shared/api"
)

// CreateNetworkLoadBalancer creates a load balancer on network, in conn's project, listening on
// listenAddress with the given backend and port. It is idempotent: an "already exists" error from
// the server is not treated as a failure.
func CreateNetworkLoadBalancer(conn *Connection, network, listenAddress string, backends []api.NetworkLoadBalancerBackend, ports []api.NetworkLoadBalancerPort) error {
	op, err := conn.Server().CreateNetworkLoadBalancer(network, api.NetworkLoadBalancersPost{
		ListenAddress: listenAddress,
		NetworkLoadBalancerPut: api.NetworkLoadBalancerPut{
			Backends: backends,
			Ports:    ports,
		},
	})
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("Cannot create load balancer %q on network %q: %w", listenAddress, network, err)
	}

	return nil
}

// UpdateNetworkLoadBalancer fetches the named load balancer, passes it to mutate for in-place
// changes, and writes the result back in a single GET-etag-then-PUT round trip. This keeps
// backend and port changes atomic: LXD validates a port's target_backend entries against the same
// request's backends list, so adding a backend and referencing it from a port must be submitted
// together rather than as two separate updates.
func UpdateNetworkLoadBalancer(conn *Connection, network, listenAddress string, mutate func(put *api.NetworkLoadBalancerPut)) error {
	s := conn.Server()

	loadBalancer, etag, err := s.GetNetworkLoadBalancer(network, listenAddress)
	if err != nil {
		return fmt.Errorf("Cannot get load balancer %q on network %q: %w", listenAddress, network, err)
	}

	put := loadBalancer.Writable()
	mutate(&put)

	op, err := s.UpdateNetworkLoadBalancer(network, listenAddress, put, etag)
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil {
		return fmt.Errorf("Cannot update load balancer %q on network %q: %w", listenAddress, network, err)
	}

	return nil
}

// DeleteNetworkLoadBalancer deletes the load balancer listening on listenAddress on network, in
// conn's project. It is safe to call unconditionally from DeferCleanup: a "not found" error is not
// treated as a failure.
func DeleteNetworkLoadBalancer(conn *Connection, network, listenAddress string) error {
	op, err := conn.Server().DeleteNetworkLoadBalancer(network, listenAddress)
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !isLoadBalancerNotFound(err) {
		return fmt.Errorf("Cannot delete load balancer %q on network %q: %w", listenAddress, network, err)
	}

	return nil
}

// GetNetworkLoadBalancerAddresses returns the listen addresses of every load balancer on network,
// in conn's project.
func GetNetworkLoadBalancerAddresses(conn *Connection, network string) ([]string, error) {
	addresses, err := conn.Server().GetNetworkLoadBalancerAddresses(network)
	if err != nil {
		return nil, fmt.Errorf("Cannot list load balancers on network %q: %w", network, err)
	}

	return addresses, nil
}
