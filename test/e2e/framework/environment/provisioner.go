// Package environment bootstraps and tears down the "e2e-testing" LXD
// project, profile, and base images shared by every scenario in this suite.
package environment

import (
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// Provisioner creates and tears down the "e2e-testing" project, profile, and base images on a
// Connection.
type Provisioner struct {
	conn *lxd.Connection
}

// New returns a Provisioner operating on conn.
func New(conn *lxd.Connection) *Provisioner {
	return &Provisioner{conn: conn}
}

// SetupEnvironment creates the project, network, profile, and base images needed for the suite,
// returning the base image fingerprints. The counterpart to TeardownEnvironment. If skipVMs is
// true, no VM-type base image is fetched and vmFingerprint is returned empty.
func (p *Provisioner) SetupEnvironment(projectName, profileName, networkName string, skipVMs bool) (containerFingerprint, vmFingerprint string, err error) {
	err = p.EnsureProject(projectName, true)
	if err != nil {
		return "", "", err
	}

	err = p.EnsureNetwork(networkName, true)
	if err != nil {
		return "", "", err
	}

	err = p.EnsureProfile(profileName, networkName, true)
	if err != nil {
		return "", "", err
	}

	return p.EnsureBaseImages(projectName, skipVMs)
}

// TeardownEnvironment deletes every instance, the profile, every network, every image, and the
// project, in that order. Networks are deleted after the profile since LXD refuses to delete a
// network still referenced by it. The counterpart to SetupEnvironment.
func (p *Provisioner) TeardownEnvironment(projectName, profileName, networkName string) error {
	err := p.DeleteAllInstances(projectName)
	if err != nil {
		return err
	}

	err = p.EnsureProfile(profileName, networkName, false)
	if err != nil {
		return err
	}

	err = p.DeleteAllNetworks(projectName)
	if err != nil {
		return err
	}

	err = p.DeleteAllImages(projectName)
	if err != nil {
		return err
	}

	return p.EnsureProject(projectName, false)
}
