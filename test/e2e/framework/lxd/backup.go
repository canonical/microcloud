package lxd

import (
	"context"
	"fmt"
	"os"
	"time"

	lxdclient "github.com/canonical/lxd/client"
	"github.com/canonical/lxd/shared/api"
	"github.com/canonical/lxd/shared/cancel"
)

// backupExpiry is how long a backup created by CreateInstanceBackup is kept by LXD if it is not
// deleted explicitly, so a failed run does not leave backups behind indefinitely.
const backupExpiry = 1 * time.Hour

// BackupOptions configures the backup created by CreateInstanceBackup.
type BackupOptions struct {
	// InstanceOnly excludes the instance's snapshots from the backup.
	InstanceOnly bool
	// OptimizedStorage stores the data in the storage driver's own binary format. Only supported
	// by some drivers (e.g. ZFS and btrfs).
	OptimizedStorage bool
	// Compression is the compression algorithm. Empty uses the server default.
	Compression string
}

// CreateInstanceBackup creates a backup named backup of instance on conn.
func CreateInstanceBackup(conn *Connection, instance, backup string, opts BackupOptions) error {
	op, err := conn.Server().CreateInstanceBackup(instance, api.InstanceBackupsPost{
		Name:                 backup,
		ExpiresAt:            time.Now().Add(backupExpiry),
		InstanceOnly:         opts.InstanceOnly,
		OptimizedStorage:     opts.OptimizedStorage,
		CompressionAlgorithm: opts.Compression,
	})
	if err != nil {
		return fmt.Errorf("Cannot create backup %q of instance %q: %w", backup, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot create backup %q of instance %q: %w", backup, instance, err)
	}

	return nil
}

// ExportInstanceBackup downloads the backup named backup of instance on conn to path, aborting if
// no progress is made within timeout (a stuck connection otherwise hangs indefinitely, since
// GetInstanceBackupFile does not time out on its own).
func ExportInstanceBackup(conn *Connection, instance, backup, path string, timeout time.Duration) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("Cannot create backup file %q: %w", path, err)
	}

	defer f.Close()

	ctx, cancelFn := context.WithTimeout(context.Background(), timeout)
	defer cancelFn()

	_, err = conn.Server().GetInstanceBackupFile(instance, backup, &lxdclient.BackupFileRequest{
		BackupFile: f,
		Canceler:   cancel.NewHTTPRequestCancellerWithContext(ctx),
	})
	if err != nil {
		return fmt.Errorf("Cannot export backup %q of instance %q: %w", backup, instance, err)
	}

	err = f.Close()
	if err != nil {
		return fmt.Errorf("Cannot close backup file %q: %w", path, err)
	}

	return nil
}

// DeleteInstanceBackup deletes the backup named backup of instance on conn. It is safe to call
// unconditionally from DeferCleanup: a "not found" error is not treated as a failure.
func DeleteInstanceBackup(conn *Connection, instance, backup string) error {
	op, err := conn.Server().DeleteInstanceBackup(instance, backup)
	if err != nil {
		if api.StatusErrorCheck(err, 404) {
			return nil
		}

		return fmt.Errorf("Cannot delete backup %q of instance %q: %w", backup, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot delete backup %q of instance %q: %w", backup, instance, err)
	}

	return nil
}

// ImportInstanceBackup creates a new instance named name on conn from the backup file at path. pool
// is the storage pool to import into ("" keeps the pool recorded in the backup). target is the
// cluster member to import on ("" lets LXD choose). devices, if set, overrides the device
// configuration recorded in the backup.
func ImportInstanceBackup(conn *Connection, path, name, pool, target string, devices map[string]map[string]string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("Cannot open backup file %q: %w", path, err)
	}

	defer f.Close()

	s := conn.Server()
	if target != "" {
		s = s.UseTarget(target)
	}

	op, err := s.CreateInstanceFromBackup(lxdclient.InstanceBackupArgs{
		BackupFile: f,
		PoolName:   pool,
		Name:       name,
		Devices:    devices,
	})
	if err != nil {
		return fmt.Errorf("Cannot import instance %q from backup file %q: %w", name, path, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot import instance %q from backup file %q: %w", name, path, err)
	}

	return nil
}
