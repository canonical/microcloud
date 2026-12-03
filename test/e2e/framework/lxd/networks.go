package lxd

import (
	"fmt"
	"math/rand"

	"github.com/canonical/lxd/shared/api"
)

// OVNUplink is the name of the cluster's OVN uplink network, set up by MicroCloud itself.
const OVNUplink = "UPLINK"

// RandomNetworkName returns a random network name prefixed with prefix.
func RandomNetworkName(prefix string) string {
	return fmt.Sprintf("%s%06d", prefix, rand.Intn(1_000_000))
}

// GetUplinkNetwork returns conn's cluster's OVN uplink network (UPLINK), which is a "physical"
// network and, per LXD's own project features, always lives in api.ProjectDefaultName regardless
// of which project conn is otherwise scoped to.
func GetUplinkNetwork(conn *Connection) (api.Network, error) {
	network, _, err := conn.Server().UseProject(api.ProjectDefaultName).GetNetwork(OVNUplink)
	if err != nil {
		return api.Network{}, fmt.Errorf("Cannot get network %q: %w", OVNUplink, err)
	}

	return *network, nil
}

// CreateOVNNetwork creates an "ovn" network named name, referencing uplink as its uplink network,
// with IPv6 enabled if ipv6 is true, in conn's project.
func CreateOVNNetwork(conn *Connection, name, uplink string, ipv6 bool) error {
	config := map[string]string{"network": uplink}
	if ipv6 {
		config["ipv6.address"] = "auto"
	}

	op, err := conn.Server().CreateNetwork(api.NetworksPost{
		Name: name,
		Type: "ovn",
		NetworkPut: api.NetworkPut{
			Config: config,
		},
	})
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("Cannot create network %q: %w", name, err)
	}

	return nil
}

// GetNetwork returns the network named name in conn's project.
func GetNetwork(conn *Connection, name string) (api.Network, error) {
	network, _, err := conn.Server().GetNetwork(name)
	if err != nil {
		return api.Network{}, fmt.Errorf("Cannot get network %q: %w", name, err)
	}

	return *network, nil
}

// DeleteNetwork deletes the network named name in conn's project. It is safe to call
// unconditionally from DeferCleanup: a "not found" error is not treated as a failure.
func DeleteNetwork(conn *Connection, name string) error {
	op, err := conn.Server().DeleteNetwork(name)
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !api.StatusErrorCheck(err, 404) {
		return fmt.Errorf("Cannot delete network %q: %w", name, err)
	}

	return nil
}

// GetNetworkNames returns the names of every "ovn" network in conn's project.
func GetNetworkNames(conn *Connection) ([]string, error) {
	networks, err := conn.Server().GetNetworks()
	if err != nil {
		return nil, fmt.Errorf("Cannot list networks: %w", err)
	}

	var names []string

	for _, network := range networks {
		if network.Type == "ovn" {
			names = append(names, network.Name)
		}
	}

	return names, nil
}

// SetNetworkConfigs sets every key/value pair in updates in the named network's config, in conn's
// project, leaving every other existing config key untouched. All of updates is applied via a
// single GET-then-PUT round trip, so related keys that must change together are submitted
// atomically.
func SetNetworkConfigs(conn *Connection, name string, updates map[string]string) error {
	s := conn.Server()

	network, etag, err := s.GetNetwork(name)
	if err != nil {
		return fmt.Errorf("Cannot get network %q: %w", name, err)
	}

	if network.Config == nil {
		network.Config = map[string]string{}
	}

	for key, value := range updates {
		network.Config[key] = value
	}

	op, err := s.UpdateNetwork(name, network.Writable(), etag)
	if err != nil {
		return fmt.Errorf("Cannot set config on network %q: %w", name, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot set config on network %q: %w", name, err)
	}

	return nil
}

// AddInstanceNIC adds a NIC device named device to instance, attached to network, on conn. The
// NIC's "name" config is explicitly set to device, so the resulting interface name inside the
// instance's reported state (see GetInstanceAddresses) is deterministic rather than whatever the
// next free "ethN" happens to be.
func AddInstanceNIC(conn *Connection, instance, device, network string) error {
	inst, etag, err := conn.Server().GetInstance(instance)
	if err != nil {
		return fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	if inst.Devices == nil {
		inst.Devices = map[string]map[string]string{}
	}

	inst.Devices[device] = map[string]string{
		"type":    "nic",
		"network": network,
		"name":    device,
	}

	op, err := conn.Server().UpdateInstance(instance, inst.Writable(), etag)
	if err != nil {
		return fmt.Errorf("Cannot add NIC %q to instance %q: %w", device, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot add NIC %q to instance %q: %w", device, instance, err)
	}

	return nil
}

// RemoveInstanceNIC removes the NIC device named device from instance, on conn.
func RemoveInstanceNIC(conn *Connection, instance, device string) error {
	inst, etag, err := conn.Server().GetInstance(instance)
	if err != nil {
		return fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	delete(inst.Devices, device)

	op, err := conn.Server().UpdateInstance(instance, inst.Writable(), etag)
	if err != nil {
		return fmt.Errorf("Cannot remove NIC %q from instance %q: %w", device, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot remove NIC %q from instance %q: %w", device, instance, err)
	}

	return nil
}

// GetInstanceAddresses returns the first global-scope IPv4 and IPv6 addresses reported for the
// named NIC device on instance, on conn. Either return value is "" if the device has no address of
// that family yet.
func GetInstanceAddresses(conn *Connection, instance, device string) (ipv4, ipv6 string, err error) {
	state, _, err := conn.Server().GetInstanceState(instance)
	if err != nil {
		return "", "", fmt.Errorf("Cannot get state of instance %q: %w", instance, err)
	}

	net, ok := state.Network[device]
	if !ok {
		return "", "", nil
	}

	for _, addr := range net.Addresses {
		if addr.Scope != "global" {
			continue
		}

		switch addr.Family {
		case "inet":
			if ipv4 == "" {
				ipv4 = addr.Address
			}

		case "inet6":
			if ipv6 == "" {
				ipv6 = addr.Address
			}
		}
	}

	return ipv4, ipv6, nil
}
