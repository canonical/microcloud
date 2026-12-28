package lxd

import (
	"fmt"

	"github.com/canonical/lxd/shared/api"
)

// CreateNetworkForward creates a forward on network, in conn's project, listening on
// listenAddress with the given ports. It is idempotent: an "already exists" error from the server
// is not treated as a failure.
func CreateNetworkForward(conn *Connection, network, listenAddress string, ports []api.NetworkForwardPort) error {
	op, err := conn.Server().CreateNetworkForward(network, api.NetworkForwardsPost{
		ListenAddress: listenAddress,
		NetworkForwardPut: api.NetworkForwardPut{
			Ports: ports,
		},
	})
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("Cannot create forward %q on network %q: %w", listenAddress, network, err)
	}

	return nil
}

// UpdateNetworkForwardPorts replaces the named forward's ports with ports, leaving its
// description and config untouched.
func UpdateNetworkForwardPorts(conn *Connection, network, listenAddress string, ports []api.NetworkForwardPort) error {
	s := conn.Server()

	forward, etag, err := s.GetNetworkForward(network, listenAddress)
	if err != nil {
		return fmt.Errorf("Cannot get forward %q on network %q: %w", listenAddress, network, err)
	}

	put := forward.Writable()
	put.Ports = ports

	op, err := s.UpdateNetworkForward(network, listenAddress, put, etag)
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil {
		return fmt.Errorf("Cannot update forward %q on network %q: %w", listenAddress, network, err)
	}

	return nil
}

// DeleteNetworkForward deletes the forward listening on listenAddress on network, in conn's
// project. It is safe to call unconditionally from DeferCleanup: a "not found" error is not
// treated as a failure.
func DeleteNetworkForward(conn *Connection, network, listenAddress string) error {
	op, err := conn.Server().DeleteNetworkForward(network, listenAddress)
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !isForwardNotFound(err) {
		return fmt.Errorf("Cannot delete forward %q on network %q: %w", listenAddress, network, err)
	}

	return nil
}

// GetNetworkForwardAddresses returns the listen addresses of every forward on network, in conn's
// project.
func GetNetworkForwardAddresses(conn *Connection, network string) ([]string, error) {
	addresses, err := conn.Server().GetNetworkForwardAddresses(network)
	if err != nil {
		return nil, fmt.Errorf("Cannot list forwards on network %q: %w", network, err)
	}

	return addresses, nil
}
