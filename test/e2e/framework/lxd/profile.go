package lxd

import (
	"fmt"
	"math/rand"

	"github.com/canonical/lxd/shared/api"
)

// RandomProfileName returns a random profile name prefixed with prefix.
func RandomProfileName(prefix string) string {
	return fmt.Sprintf("%s%06d", prefix, rand.Intn(1_000_000))
}

// CreateProfile creates a profile on conn. It is idempotent: an "already exists" error from the
// server is not treated as a failure.
func CreateProfile(conn *Connection, name string, put api.ProfilePut) error {
	err := conn.Server().CreateProfile(api.ProfilesPost{Name: name, ProfilePut: put})
	if err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("Cannot create profile %q: %w", name, err)
	}

	return nil
}

// DeleteProfile deletes the named profile on conn. It is safe to call unconditionally: a "not
// found" error, or a "project not found" error if the profile's project has already been
// deleted, is not treated as a failure.
func DeleteProfile(conn *Connection, name string) error {
	err := conn.Server().DeleteProfile(name)
	if err != nil && !api.StatusErrorCheck(err, 404) && !isProjectNotFound(err) {
		return fmt.Errorf("Cannot delete profile %q: %w", name, err)
	}

	return nil
}
