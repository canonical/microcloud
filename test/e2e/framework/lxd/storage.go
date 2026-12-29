package lxd

import (
	"fmt"
	"math/rand"
	"strings"
	"time"

	lxdclient "github.com/canonical/lxd/client"
	"github.com/canonical/lxd/shared/api"
)

// markerExecTimeout bounds how long WriteMarkerFile/ReadMarkerFile wait for their in-guest command
// to complete.
const markerExecTimeout = 1 * time.Minute

// customVolumeType is the LXD storage volume "type" used for every volume this suite creates (as
// opposed to "image"/"container"/"virtual-machine" volumes, which are managed internally by LXD
// rather than directly by callers of this package).
const customVolumeType = "custom"

// LocalPool and RemotePool are the names of the storage pools MicroCloud sets up
// (service.DefaultZFSPool and service.DefaultCephPool). They are redeclared here rather than
// imported from the main module, which this suite deliberately does not depend on so that it
// stays buildable without MicroCloud's dqlite/CGO dependencies.
const (
	// LocalPool is backed by a member-local driver (e.g. ZFS), so its volumes belong to a single
	// cluster member and have to be created with that member as their target.
	LocalPool = "local"

	// RemotePool is backed by Ceph RBD, so its volumes are cluster-wide and are created without
	// a target. They can still only be attached to instances on one member at a time.
	RemotePool = "remote"
)

// GetStoragePools returns every storage pool on conn, in whatever state it is in (including pools
// that are not usable yet, e.g. "Pending" ones): it is up to the caller to filter by Status.
func GetStoragePools(conn *Connection) ([]api.StoragePool, error) {
	pools, err := conn.Server().GetStoragePools()
	if err != nil {
		return nil, fmt.Errorf("Cannot list storage pools: %w", err)
	}

	return pools, nil
}

// GetStoragePoolResources returns the space/inode usage and capacity of pool, on conn. For a
// cluster-wide pool (e.g. a Ceph "remote" pool), this reports the pool's shared capacity and does
// not need to be scoped to any one member; a member-local pool (e.g. a ZFS "local" pool) would
// need the caller to use conn.Server().UseTarget(member) itself before calling this. pool is just
// a parameter here; the current callers in this suite only invoke this against the remote pool.
func GetStoragePoolResources(conn *Connection, pool string) (*api.ResourcesStoragePool, error) {
	resources, err := conn.Server().GetStoragePoolResources(pool)
	if err != nil {
		return nil, fmt.Errorf("Cannot get resources for storage pool %q: %w", pool, err)
	}

	return resources, nil
}

// RandomVolumeName returns a random custom volume name prefixed with prefix, safe to use
// concurrently across specs.
func RandomVolumeName(prefix string) string {
	return fmt.Sprintf("%s%06d", prefix, rand.Intn(1_000_000))
}

// CreateVolume creates a filesystem-content-type custom volume named name on pool, with the given
// size (an LXD size string, e.g. "16MiB"), on conn. target is the cluster member to create the
// volume on and is required for member-local pools (e.g. a ZFS/btrfs "local" pool); pass "" for
// cluster-wide pools (e.g. a Ceph "remote" pool), where the call isn't scoped to any one member.
func CreateVolume(conn *Connection, pool, name, target, size string) error {
	req := api.StorageVolumesPost{
		Name:        name,
		Type:        customVolumeType,
		ContentType: "filesystem",
		StorageVolumePut: api.StorageVolumePut{
			Config: map[string]string{
				"size": size,
			},
		},
	}

	s := conn.Server()
	if target != "" {
		s = s.UseTarget(target)
	}

	op, err := s.CreateStoragePoolVolume(pool, req)
	if err != nil {
		return fmt.Errorf("Cannot create volume %q on pool %q: %w", name, pool, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot create volume %q on pool %q: %w", name, pool, err)
	}

	return nil
}

// DeleteVolume deletes the named custom volume from pool, on conn. It is safe to call
// unconditionally from DeferCleanup: a "not found" error is not treated as a failure. The volume's
// own location (member, for a member-local pool; none, for a cluster-wide pool) is looked up
// first, so this works correctly even for a volume that has been renamed or moved since it was
// created (the caller doesn't need to track its current target itself).
func DeleteVolume(conn *Connection, pool, name string) error {
	target, err := volumeTarget(conn, pool, name)
	if err != nil {
		if api.StatusErrorCheck(err, 404) {
			return nil
		}

		return err
	}

	s := conn.Server()
	if target != "" {
		s = s.UseTarget(target)
	}

	op, err := s.DeleteStoragePoolVolume(pool, customVolumeType, name)
	if err != nil {
		if api.StatusErrorCheck(err, 404) {
			return nil
		}

		return fmt.Errorf("Cannot delete volume %q from pool %q: %w", name, pool, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot delete volume %q from pool %q: %w", name, pool, err)
	}

	return nil
}

// GetVolumeNames returns the names of every custom volume on pool, on conn.
func GetVolumeNames(conn *Connection, pool string) ([]string, error) {
	names, err := conn.Server().GetStoragePoolVolumeNames(pool)
	if err != nil {
		return nil, fmt.Errorf("Cannot list volumes on pool %q: %w", pool, err)
	}

	// GetStoragePoolVolumeNames returns every volume on the pool (regardless of type) prefixed
	// with its type (e.g. "custom/foo", "image/<fingerprint>"), since the same pool can hold
	// same-named volumes of different types. Only "custom" ones are what this package (and its
	// callers) care about, so keep just those, with the prefix stripped.
	const prefix = customVolumeType + "/"

	plain := make([]string, 0, len(names))
	for _, name := range names {
		rest, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}

		plain = append(plain, rest)
	}

	return plain, nil
}

// volumeTarget returns the cluster member the named custom volume on pool is located on ("" for a
// cluster-wide pool's volume, e.g. Ceph).
func volumeTarget(conn *Connection, pool, name string) (string, error) {
	vol, _, err := conn.Server().GetStoragePoolVolume(pool, customVolumeType, name)
	if err != nil {
		return "", fmt.Errorf("Cannot get volume %q on pool %q: %w", name, pool, err)
	}

	if vol.Location == "none" {
		return "", nil
	}

	return vol.Location, nil
}

// DiskDeviceConfig returns the device config map for a custom volume disk device attached from
// pool, mounted at path.
func DiskDeviceConfig(pool, volume, path string) map[string]string {
	return map[string]string{
		"type":   "disk",
		"pool":   pool,
		"source": volume,
		"path":   path,
	}
}

// AttachVolumeToInstance attaches the named custom volume from pool to instance as a disk device
// named device, mounted at path, on conn. The instance may be running or stopped; this only
// updates its device configuration (it does not itself start the instance).
func AttachVolumeToInstance(conn *Connection, pool, volume, instance, device, path string) error {
	inst, etag, err := conn.Server().GetInstance(instance)
	if err != nil {
		return fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	if inst.Devices == nil {
		inst.Devices = map[string]map[string]string{}
	}

	inst.Devices[device] = DiskDeviceConfig(pool, volume, path)

	op, err := conn.Server().UpdateInstance(instance, inst.Writable(), etag)
	if err != nil {
		return fmt.Errorf("Cannot attach volume %q to instance %q: %w", volume, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot attach volume %q to instance %q: %w", volume, instance, err)
	}

	return nil
}

// DetachVolumeFromInstance removes the disk device named device from instance, on conn.
func DetachVolumeFromInstance(conn *Connection, instance, device string) error {
	inst, etag, err := conn.Server().GetInstance(instance)
	if err != nil {
		return fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	delete(inst.Devices, device)

	op, err := conn.Server().UpdateInstance(instance, inst.Writable(), etag)
	if err != nil {
		return fmt.Errorf("Cannot detach device %q from instance %q: %w", device, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot detach device %q from instance %q: %w", device, instance, err)
	}

	return nil
}

// RenameVolume renames the custom volume named oldName to newName, in place on pool, on conn. This
// only supports a same-pool rename; use MoveVolumeToPool to move a volume to a different pool.
func RenameVolume(conn *Connection, pool, oldName, newName string) error {
	op, err := conn.Server().RenameStoragePoolVolume(pool, customVolumeType, oldName, api.StorageVolumePost{
		Name: newName,
	})
	if err != nil {
		return fmt.Errorf("Cannot rename volume %q to %q on pool %q: %w", oldName, newName, pool, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot rename volume %q to %q on pool %q: %w", oldName, newName, pool, err)
	}

	return nil
}

// MoveVolumeToPool moves the custom volume named name from srcPool to dstPool, naming it dstName
// at its destination, on conn.
func MoveVolumeToPool(conn *Connection, srcPool, name, dstPool, dstName string) error {
	vol, _, err := conn.Server().GetStoragePoolVolume(srcPool, customVolumeType, name)
	if err != nil {
		return fmt.Errorf("Cannot get volume %q on pool %q: %w", name, srcPool, err)
	}

	// MoveStoragePoolVolume requires its "source" argument to be literally the same
	// lxdclient.InstanceServer value as the one the call is made on (it's rejected otherwise, even
	// for two values that both point at the same remote) -- so a single server value is used for
	// both.
	s := conn.Server()

	rop, err := s.MoveStoragePoolVolume(dstPool, s, srcPool, *vol, &lxdclient.StoragePoolVolumeMoveArgs{
		StoragePoolVolumeCopyArgs: lxdclient.StoragePoolVolumeCopyArgs{
			Name: dstName,
		},
	})
	if err != nil {
		return fmt.Errorf("Cannot move volume %q from pool %q to %q/%q: %w", name, srcPool, dstPool, dstName, err)
	}

	err = rop.Wait()
	if err != nil {
		return fmt.Errorf("Cannot move volume %q from pool %q to %q/%q: %w", name, srcPool, dstPool, dstName, err)
	}

	return nil
}

// CopyVolume copies the custom volume named srcName to a new volume named dstName, on the same
// pool, on conn. The copy is a fully independent duplicate: later changes to either volume don't
// affect the other.
func CopyVolume(conn *Connection, pool, srcName, dstName string) error {
	vol, _, err := conn.Server().GetStoragePoolVolume(pool, customVolumeType, srcName)
	if err != nil {
		return fmt.Errorf("Cannot get volume %q on pool %q: %w", srcName, pool, err)
	}

	s := conn.Server()

	rop, err := s.CopyStoragePoolVolume(pool, s, pool, *vol, &lxdclient.StoragePoolVolumeCopyArgs{
		Name: dstName,
	})
	if err != nil {
		return fmt.Errorf("Cannot copy volume %q to %q on pool %q: %w", srcName, dstName, pool, err)
	}

	err = rop.Wait()
	if err != nil {
		return fmt.Errorf("Cannot copy volume %q to %q on pool %q: %w", srcName, dstName, pool, err)
	}

	return nil
}

// WriteMarkerFile writes a randomly generated marker string to path inside instance, on conn, and
// returns that marker so the caller can later confirm it round-tripped intact via ReadMarkerFile.
func WriteMarkerFile(conn *Connection, instance, path string) (marker string, err error) {
	marker = fmt.Sprintf("marker-%06d", rand.Intn(1_000_000))

	command := []string{"bash", "-c", fmt.Sprintf("echo %s > %s", marker, path)}

	stdout, stderr, rc, err := ExecInInstanceOn(conn.Server(), instance, command, nil, markerExecTimeout)
	if err != nil {
		return "", fmt.Errorf("Cannot write marker file %q in instance %q: %w", path, instance, err)
	}

	if rc != 0 {
		return "", fmt.Errorf("Cannot write marker file %q in instance %q: Command exited with code %d (output: %s)", path, instance, rc, stdout+stderr)
	}

	return marker, nil
}

// ReadMarkerFile returns the content written to path inside instance, on conn (trimmed of its
// trailing newline), as previously written by WriteMarkerFile.
func ReadMarkerFile(conn *Connection, instance, path string) (string, error) {
	command := []string{"cat", path}

	stdout, stderr, rc, err := ExecInInstanceOn(conn.Server(), instance, command, nil, markerExecTimeout)
	if err != nil {
		return "", fmt.Errorf("Cannot read marker file %q in instance %q: %w", path, instance, err)
	}

	if rc != 0 {
		return "", fmt.Errorf("Cannot read marker file %q in instance %q: Command exited with code %d (output: %s)", path, instance, rc, stdout+stderr)
	}

	return strings.TrimRight(stdout, "\n"), nil
}

// FillFile writes exactly sizeBytes of zeroed data to path inside instance, on conn, bounded by
// timeout. Unlike setting a custom volume's own "size" config (which only reserves a quota on
// thinly-provisioned backends such as Ceph RBD), this actually consumes that much real space on
// the backing storage pool, since it writes genuine data through the guest's filesystem. sizeBytes
// is rounded down to the nearest whole mebibyte.
func FillFile(conn *Connection, instance, path string, sizeBytes int64, timeout time.Duration) error {
	const mebibyte = 1024 * 1024

	count := sizeBytes / mebibyte

	// Writes bypass the page cache (oflag=direct): buffering gigabyte-scale writes in the page
	// cache can otherwise exceed a memory-constrained instance's own cgroup memory limit faster
	// than writeback can keep up, getting the write OOM-killed well before sizeBytes is reached.
	command := []string{"dd", "if=/dev/zero", "of=" + path, "bs=1M", fmt.Sprintf("count=%d", count), "oflag=direct"}

	stdout, stderr, rc, err := ExecInInstanceOn(conn.Server(), instance, command, nil, timeout)
	if err != nil {
		return fmt.Errorf("Cannot fill file %q in instance %q: %w", path, instance, err)
	}

	if rc != 0 {
		return fmt.Errorf("Cannot fill file %q in instance %q: Command exited with code %d (output: %s)", path, instance, rc, stdout+stderr)
	}

	return nil
}
