package lxd

import (
	"fmt"

	"github.com/canonical/lxd/shared/api"
)

// MigrateInstance live-migrates instance to targetMember on conn, without stopping it first. The
// instance must have migration.stateful set to "true" (and, when it is backed by a member-local
// storage pool, its root disk's size.state configured) for this to actually be a live transfer
// rather than a cold stop-copy-start move; see "Live migration" in LXD's instance migration
// documentation.
func MigrateInstance(conn *Connection, instance, targetMember string) error {
	op, err := conn.Server().UseTarget(targetMember).MigrateInstance(instance, api.InstancePost{
		Name:      instance,
		Migration: true,
		Live:      true,
	})
	if err != nil {
		return fmt.Errorf("Cannot migrate instance %q to %q: %w", instance, targetMember, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot migrate instance %q to %q: %w", instance, targetMember, err)
	}

	return nil
}
