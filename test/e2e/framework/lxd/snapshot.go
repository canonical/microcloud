package lxd

import (
	"fmt"

	"github.com/canonical/lxd/shared/api"
)

// CreateInstanceSnapshot creates a stateless snapshot named snapshot of instance on conn.
func CreateInstanceSnapshot(conn *Connection, instance, snapshot string) error {
	op, err := conn.Server().CreateInstanceSnapshot(instance, api.InstanceSnapshotsPost{Name: snapshot})
	if err != nil {
		return fmt.Errorf("Cannot create snapshot %q of instance %q: %w", snapshot, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot create snapshot %q of instance %q: %w", snapshot, instance, err)
	}

	return nil
}

// RestoreInstanceSnapshot restores instance on conn to its snapshot named snapshot. The instance
// keeps its current running state.
func RestoreInstanceSnapshot(conn *Connection, instance, snapshot string) error {
	inst, etag, err := conn.Server().GetInstance(instance)
	if err != nil {
		return fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	put := inst.Writable()
	put.Restore = snapshot

	op, err := conn.Server().UpdateInstance(instance, put, etag)
	if err != nil {
		return fmt.Errorf("Cannot restore instance %q to snapshot %q: %w", instance, snapshot, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot restore instance %q to snapshot %q: %w", instance, snapshot, err)
	}

	return nil
}

// DeleteInstanceSnapshot deletes the snapshot named snapshot of instance on conn. It is safe to
// call unconditionally from DeferCleanup: a "not found" error is not treated as a failure.
func DeleteInstanceSnapshot(conn *Connection, instance, snapshot string) error {
	op, err := conn.Server().DeleteInstanceSnapshot(instance, snapshot, "")
	if err != nil {
		if api.StatusErrorCheck(err, 404) {
			return nil
		}

		return fmt.Errorf("Cannot delete snapshot %q of instance %q: %w", snapshot, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot delete snapshot %q of instance %q: %w", snapshot, instance, err)
	}

	return nil
}

// GetInstanceSnapshotNames returns the names of every snapshot of instance on conn.
func GetInstanceSnapshotNames(conn *Connection, instance string) ([]string, error) {
	names, err := conn.Server().GetInstanceSnapshotNames(instance)
	if err != nil {
		return nil, fmt.Errorf("Cannot list snapshots of instance %q: %w", instance, err)
	}

	return names, nil
}
