package framework

import (
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// remoteConnection is the cached *lxd.Connection returned by GetRemoteConnection.
var remoteConnection *lxd.Connection

// GetRemoteConnection returns the shared *lxd.Connection to Remote(), scoped to ProjectName,
// connecting lazily on first call and reusing the same connection on every subsequent call.
func GetRemoteConnection() (*lxd.Connection, error) {
	if remoteConnection != nil {
		return remoteConnection, nil
	}

	conn, err := lxd.Connect(Remote(), ProjectName)
	if err != nil {
		return nil, err
	}

	remoteConnection = conn

	return remoteConnection, nil
}

// ConnectProject returns a new *lxd.Connection to Remote(), scoped to projectName. Unlike
// GetRemoteConnection, the connection is deliberately not cached: it is meant for the short-lived,
// spec-owned projects created next to ProjectName, which must not outlive the spec that created
// them.
func ConnectProject(projectName string) (*lxd.Connection, error) {
	return lxd.Connect(Remote(), projectName)
}
