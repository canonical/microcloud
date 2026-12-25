package lxd

import (
	"fmt"
	"math/rand"
	"strconv"
	"time"

	lxdclient "github.com/canonical/lxd/client"
	"github.com/canonical/lxd/shared/api"
	"github.com/canonical/lxd/shared/revert"
)

// sshProbePort is the TCP port probed by ProbeSSHReachability to check reachability between
// instances.
const sshProbePort = 22

// RandomInstanceName returns a random instance name prefixed with prefix, safe to use concurrently
// across specs.
func RandomInstanceName(prefix string) string {
	return fmt.Sprintf("%s%06d", prefix, rand.Intn(1_000_000))
}

// Spec describes the instance LaunchInstance should create.
type Spec struct {
	// Name is the instance's name.
	Name string
	// Type is the instance type (container or VM).
	Type api.InstanceType
	// Target is the cluster member to launch the instance on.
	Target string
	// Fingerprint is the source image's fingerprint.
	Fingerprint string
	// Profile is the single profile to apply to the instance.
	Profile string
	// Config, if set, is passed as the instance's own config.
	Config map[string]string
	// Devices, if set, adds these devices to the instance at creation time, keyed by device name.
	// An entry named "root" overrides the root disk device the profile provides.
	Devices map[string]map[string]string
}

// AllInterfacesDHCPNetworkConfig is a cloud-init.network-config value that enables DHCPv4/DHCPv6
// on every network interface the instance has at boot, rather than cloud-init's own default
// fallback behavior.
const AllInterfacesDHCPNetworkConfig = `version: 2
ethernets:
  alldhcp:
    match:
      name: "*"
    dhcp4: true
    dhcp6: true
`

// LaunchInstance creates and starts an instance from spec on conn.
func LaunchInstance(conn *Connection, spec Spec) error {
	post := api.InstancesPost{
		Name: spec.Name,
		Type: spec.Type,
		Source: api.InstanceSource{
			Type:        "image",
			Fingerprint: spec.Fingerprint,
		},
		InstancePut: api.InstancePut{
			Profiles: []string{spec.Profile},
			Config:   spec.Config,
			Devices:  spec.Devices,
		},
		Start: true,
	}

	op, err := conn.Server().UseTarget(spec.Target).CreateInstance(post)
	if err != nil {
		return fmt.Errorf("Cannot create instance %q on %q: %w", spec.Name, spec.Target, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot create instance %q on %q: %w", spec.Name, spec.Target, err)
	}

	return nil
}

// LaunchMixedInstances launches one instance per cluster member on conn, alternating container/VM
// in member order, each named RandomInstanceName(prefix). It uses the fingerprints returned by
// environment.Provisioner.EnsureBaseImages. If any launch fails, any instances already launched
// are deleted before returning the error. If skipVMs is true, every instance is a container
// (vmFingerprint is ignored).
func LaunchMixedInstances(conn *Connection, prefix string, containerFingerprint, vmFingerprint string, profileName string, skipVMs bool) ([]string, error) {
	members, err := conn.Server().GetClusterMembers()
	if err != nil {
		return nil, fmt.Errorf("Cannot list cluster members: %w", err)
	}

	reverter := revert.New()
	defer reverter.Fail()

	names := make([]string, 0, len(members))
	for i, member := range members {
		name := RandomInstanceName(prefix)

		instanceType := api.InstanceTypeContainer
		fingerprint := containerFingerprint
		if !skipVMs && i%2 == 1 {
			instanceType = api.InstanceTypeVM
			fingerprint = vmFingerprint
		}

		err := LaunchInstance(conn, Spec{
			Name:        name,
			Type:        instanceType,
			Target:      member.ServerName,
			Fingerprint: fingerprint,
			Profile:     profileName,
		})
		if err != nil {
			return nil, err
		}

		reverter.Add(func() {
			// Best-effort cleanup of whatever was already launched: the original launch error
			// above is what's returned/matters here, so this deletion's own error is discarded
			// rather than masking it (DeleteInstance already tolerates "not found").
			_ = DeleteInstance(conn, name)
		})

		names = append(names, name)
	}

	reverter.Success()

	return names, nil
}

// DeleteInstance stops (if running) and deletes the instance on conn. It is safe to call
// unconditionally from DeferCleanup: a "not found" error is not treated as a failure.
func DeleteInstance(conn *Connection, name string) error {
	state, _, err := conn.Server().GetInstanceState(name)
	if err != nil {
		if api.StatusErrorCheck(err, 404) {
			return nil
		}

		return fmt.Errorf("Cannot get state of instance %q: %w", name, err)
	}

	if state.Status == api.Running.String() {
		op, err := conn.Server().UpdateInstanceState(name, api.InstanceStatePut{Action: "stop", Force: true}, "")
		if err != nil {
			return fmt.Errorf("Cannot stop instance %q: %w", name, err)
		}

		err = op.Wait()
		if err != nil {
			return fmt.Errorf("Cannot stop instance %q: %w", name, err)
		}
	}

	op, err := conn.Server().DeleteInstance(name, false)
	if err != nil {
		if api.StatusErrorCheck(err, 404) {
			return nil
		}

		return fmt.Errorf("Cannot delete instance %q: %w", name, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot delete instance %q: %w", name, err)
	}

	return nil
}

// GetInstanceNames returns the names of all instances in conn's project.
func GetInstanceNames(conn *Connection) ([]string, error) {
	names, err := conn.Server().GetInstanceNames(api.InstanceTypeAny)
	if err != nil {
		return nil, fmt.Errorf("Cannot list instances in project=%s: %w", conn.Project(), err)
	}

	return names, nil
}

// GetInstanceNamesByMember returns the names of instances located on member, in conn's project.
func GetInstanceNamesByMember(conn *Connection, member string) ([]string, error) {
	instances, err := conn.Server().GetInstances(lxdclient.GetInstancesArgs{})
	if err != nil {
		return nil, fmt.Errorf("Cannot list instances in member=%s project=%s: %w", member, conn.Project(), err)
	}

	names := make([]string, 0, len(instances))
	for _, i := range instances {
		if i.Location != member {
			continue
		}

		names = append(names, i.Name)
	}

	return names, nil
}

// GetInstanceIPv4 returns the first global-scope IPv4 address reported for the instance on conn,
// or "" if it has none yet.
func GetInstanceIPv4(conn *Connection, name string) (string, error) {
	state, _, err := conn.Server().GetInstanceState(name)
	if err != nil {
		return "", fmt.Errorf("Cannot get state of instance %q: %w", name, err)
	}

	for _, net := range state.Network {
		for _, addr := range net.Addresses {
			if addr.Family == "inet" && addr.Scope == "global" {
				return addr.Address, nil
			}
		}
	}

	return "", nil
}

// GetInstanceStatus returns the instance's current status (e.g. "Running", "Stopped") on conn.
func GetInstanceStatus(conn *Connection, name string) (string, error) {
	state, _, err := conn.Server().GetInstanceState(name)
	if err != nil {
		return "", fmt.Errorf("Cannot get state of instance %q: %w", name, err)
	}

	return state.Status, nil
}

// EnsureInstanceState moves the instance on conn to the given status (api.Running or
// api.Stopped) if it is not already in it.
func EnsureInstanceState(conn *Connection, name string, status api.StatusCode) error {
	var action string
	switch status {
	case api.Running:
		action = "start"
	case api.Stopped:
		action = "stop"
	default:
		return fmt.Errorf("Unsupported instance state %q", status)
	}

	state, _, err := conn.Server().GetInstanceState(name)
	if err != nil {
		return fmt.Errorf("Cannot get state of instance %q: %w", name, err)
	}

	if state.Status == status.String() {
		return nil
	}

	op, err := conn.Server().UpdateInstanceState(name, api.InstanceStatePut{Action: action}, "")
	if err != nil {
		return fmt.Errorf("Cannot %s instance %q: %w", action, name, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot %s instance %q: %w", action, name, err)
	}

	return nil
}

// CopyOptions configures the copy made by CopyInstance.
type CopyOptions struct {
	// Target is the cluster member to create the copy on ("" lets LXD choose).
	Target string
	// InstanceOnly excludes the instance's snapshots from the copy.
	InstanceOnly bool
	// Profiles, if set, replaces the profiles of the copy. Needed when copying into a project
	// that does not have the source instance's profiles.
	Profiles []string
	// Devices, if set, replaces the device configuration of the copy.
	Devices map[string]map[string]string
}

// CopyInstance copies instance on src to a new instance named newName on dst. src and dst may be
// scoped to different projects of the same cluster.
func CopyInstance(src, dst *Connection, instance, newName string, opts CopyOptions) error {
	inst, _, err := src.Server().GetInstance(instance)
	if err != nil {
		return fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	if opts.Profiles != nil {
		inst.Profiles = opts.Profiles
	}

	if opts.Devices != nil {
		inst.Devices = opts.Devices
	}

	s := dst.Server()
	if opts.Target != "" {
		s = s.UseTarget(opts.Target)
	}

	op, err := s.CopyInstance(src.Server(), *inst, &lxdclient.InstanceCopyArgs{
		Name:         newName,
		InstanceOnly: opts.InstanceOnly,
		// Snapshots record their own profiles, which must also be replaced when the target
		// project does not have the source's profiles.
		OverrideSnapshotProfiles: opts.Profiles != nil,
	})
	if err != nil {
		return fmt.Errorf("Cannot copy instance %q to %q in project %q: %w", instance, newName, dst.Project(), err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot copy instance %q to %q in project %q: %w", instance, newName, dst.Project(), err)
	}

	return nil
}

// SetInstanceConfig sets the config key to value on instance on conn.
func SetInstanceConfig(conn *Connection, instance, key, value string) error {
	inst, etag, err := conn.Server().GetInstance(instance)
	if err != nil {
		return fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	if inst.Config == nil {
		inst.Config = map[string]string{}
	}

	inst.Config[key] = value

	op, err := conn.Server().UpdateInstance(instance, inst.Writable(), etag)
	if err != nil {
		return fmt.Errorf("Cannot set config %q on instance %q: %w", key, instance, err)
	}

	err = op.Wait()
	if err != nil {
		return fmt.Errorf("Cannot set config %q on instance %q: %w", key, instance, err)
	}

	return nil
}

// GetInstanceConfig returns the value of the config key on instance on conn, or "" if unset.
func GetInstanceConfig(conn *Connection, instance, key string) (string, error) {
	inst, _, err := conn.Server().GetInstance(instance)
	if err != nil {
		return "", fmt.Errorf("Cannot get instance %q: %w", instance, err)
	}

	return inst.Config[key], nil
}

// ProbeSSHReachability attempts, once, to open a TCP connection from inside src to dst's SSH port,
// returning the combined stdout/stderr output. It returns an error if dst has no IPv4 address yet,
// the probe could not be started, or it exited non-zero.
func ProbeSSHReachability(conn *Connection, src, dst string) (output string, err error) {
	dstIPv4, err := GetInstanceIPv4(conn, dst)
	if err != nil {
		return "", err
	}

	if dstIPv4 == "" {
		return "", fmt.Errorf("Instance %q has no IPv4 address yet", dst)
	}

	return ProbeAddressReachability(conn, src, dstIPv4)
}

// ProbeAddressReachability attempts, once, to open a TCP connection from inside src (an instance
// name) to dstAddr's SSH port, returning the combined stdout/stderr output. dstAddr is a raw
// address literal (IPv4 or IPv6) rather than an instance name, so this also works for probing an
// address that no longer belongs to any live instance (e.g. after a NIC was detached). It returns
// an error if the probe could not be started or it exited non-zero.
func ProbeAddressReachability(conn *Connection, src, dstAddr string) (output string, err error) {
	return ProbePortReachability(conn, src, dstAddr, sshProbePort)
}

// ProbePortReachability is ProbeAddressReachability with an explicit destination port, for probing
// a forward or load balancer's listen address on a port other than sshProbePort. The destination is
// still expected to ultimately answer with an SSH banner (e.g. because the port is forwarded to an
// instance's own SSH port), since the probe greps for it.
func ProbePortReachability(conn *Connection, src, dstAddr string, port int) (output string, err error) {
	// The connection attempt is bounded to probeTimeout: bash's /dev/tcp has no timeout of its
	// own, and a genuinely unreachable destination (as opposed to one that actively refuses the
	// connection) would otherwise block for the kernel's default TCP SYN-retry duration (commonly
	// ~2 minutes), which would blow through a caller's retry budget in a single attempt.
	const probeTimeout = 5 * time.Second

	// execTimeout bounds how long the exec itself (as opposed to the inner "timeout" command
	// wrapping the probe) may block, comfortably larger than probeTimeout so it only ever acts as
	// a backstop against the exec operation itself getting stuck.
	const execTimeout = 10 * time.Second

	command := []string{"timeout", strconv.Itoa(int(probeTimeout.Seconds())), "bash", "-c",
		fmt.Sprintf("grep -qm1 ^SSH- < /dev/tcp/%s/%d", dstAddr, port)}

	stdout, stderr, rc, err := ExecInInstanceOn(conn.Server(), src, command, nil, execTimeout)
	output = stdout + stderr
	if err != nil {
		return output, fmt.Errorf("Cannot probe from %q to %s:%d: %w", src, dstAddr, port, err)
	}

	if rc != 0 {
		return output, fmt.Errorf("Cannot probe from %q to %s:%d: exited with code %d", src, dstAddr, port, rc)
	}

	return output, nil
}
