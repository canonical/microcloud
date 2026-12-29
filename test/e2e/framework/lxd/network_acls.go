package lxd

import (
	"fmt"
	"math/rand"

	"github.com/canonical/lxd/shared/api"
)

// RandomACLName returns a random network ACL name prefixed with prefix.
func RandomACLName(prefix string) string {
	return fmt.Sprintf("%s%06d", prefix, rand.Intn(1_000_000))
}

// CreateNetworkACL creates a network ACL named name, with no rules, in conn's project.
func CreateNetworkACL(conn *Connection, name string) error {
	op, err := conn.Server().CreateNetworkACL(api.NetworkACLsPost{
		NetworkACLPost: api.NetworkACLPost{Name: name},
	})
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("Cannot create network ACL %q: %w", name, err)
	}

	return nil
}

// GetNetworkACLNames returns the names of every network ACL in conn's project.
func GetNetworkACLNames(conn *Connection) ([]string, error) {
	names, err := conn.Server().GetNetworkACLNames()
	if err != nil {
		return nil, fmt.Errorf("Cannot list network ACLs: %w", err)
	}

	return names, nil
}

// UpdateNetworkACLIngress replaces the named network ACL's ingress rules with ingress.
func UpdateNetworkACLIngress(conn *Connection, name string, ingress []api.NetworkACLRule) error {
	s := conn.Server()

	acl, etag, err := s.GetNetworkACL(name)
	if err != nil {
		return fmt.Errorf("Cannot get network ACL %q: %w", name, err)
	}

	put := acl.Writable()
	put.Ingress = ingress

	op, err := s.UpdateNetworkACL(name, put, etag)
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil {
		return fmt.Errorf("Cannot update network ACL %q: %w", name, err)
	}

	return nil
}

// DeleteNetworkACL deletes the network ACL named name in conn's project.
func DeleteNetworkACL(conn *Connection, name string) error {
	op, err := conn.Server().DeleteNetworkACL(name)
	if err == nil && op != nil {
		err = op.Wait()
	}

	if err != nil && !api.StatusErrorCheck(err, 404) {
		return fmt.Errorf("Cannot delete network ACL %q: %w", name, err)
	}

	return nil
}

// AttachNetworkACL attaches the network ACL named aclName to network, in conn's project, with a
// default-reject ingress posture: only traffic explicitly allowed by the ACL's rules gets through.
func AttachNetworkACL(conn *Connection, network, aclName string) error {
	return SetNetworkConfigs(conn, network, map[string]string{
		"security.acls":                        aclName,
		"security.acls.default.ingress.action": "reject",
	})
}

// DetachNetworkACL detaches any network ACLs from network, in conn's project, reverting it to an
// unrestricted ingress posture.
func DetachNetworkACL(conn *Connection, network string) error {
	return SetNetworkConfigs(conn, network, map[string]string{
		"security.acls":                        "",
		"security.acls.default.ingress.action": "",
	})
}
