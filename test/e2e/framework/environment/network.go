package environment

import (
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// EnsureNetwork creates or deletes the e2e-testing "ovn" network (referencing lxd.OVNUplink, with
// IPv6 enabled), depending on create. Both directions are idempotent: creating an already-existing
// network, or deleting a nonexistent one, is not an error.
func (p *Provisioner) EnsureNetwork(networkName string, create bool) error {
	if create {
		return lxd.CreateOVNNetwork(p.conn, networkName, lxd.OVNUplink, true)
	}

	return lxd.DeleteNetwork(p.conn, networkName)
}

// DeleteAllNetworks deletes every "ovn" network in the "e2e-testing" project, unconditionally.
// This is a teardown safety net, mirroring DeleteAllInstances: scenarios are expected to clean up
// their own networks via DeferCleanup, but a spec that crashed mid-run could leave some behind,
// which would otherwise make EnsureProject(projectName, false) fail.
func (p *Provisioner) DeleteAllNetworks(projectName string) error {
	names, err := lxd.GetNetworkNames(p.conn)
	if err != nil {
		return err
	}

	for _, name := range names {
		err := lxd.DeleteNetwork(p.conn, name)
		if err != nil {
			return err
		}
	}

	return nil
}
