package scenarios

import (
	"fmt"

	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// snapshotConfigKey is the user config key used to check that a snapshot restore also restores
// instance configuration.
const snapshotConfigKey = "user.e2e-snapshot"

// launchSnapshotRestoreInstance launches an instance of instanceType targeted at member, with its
// root disk on pool, and registers its cleanup.
func launchSnapshotRestoreInstance(conn *lxd.Connection, prefix, member string, instanceType api.InstanceType, pool, fingerprint string) (string, error) {
	name := lxd.RandomInstanceName(prefix)

	ginkgo.DeferCleanup(lxd.DeleteInstance, conn, name)

	err := lxd.LaunchInstance(conn, lxd.Spec{
		Name:        name,
		Type:        instanceType,
		Target:      member,
		Fingerprint: fingerprint,
		Profile:     framework.ProfileName,
		// The root disk is overridden rather than inherited from the profile, so the
		// instance lands on the pool under test.
		Devices: map[string]map[string]string{
			"root": {
				"path": "/",
				"pool": pool,
				"type": "disk",
			},
		},
	})
	if err != nil {
		return "", err
	}

	gomega.Eventually(func(g gomega.Gomega) {
		status, err := lxd.GetInstanceStatus(conn, name)
		g.Expect(err).NotTo(gomega.HaveOccurred())
		g.Expect(status).To(gomega.Equal(api.Running.String()))
	}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

	return name, nil
}

var _ = ginkgo.Describe("Instance snapshot and restore", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, func() {
	var (
		conn                 *lxd.Connection
		members              []string
		containerFingerprint string
		vmFingerprint        string
	)

	ginkgo.BeforeAll(func() {
		p, err := framework.GetProvisioner()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		containerFingerprint, vmFingerprint, err = p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		conn, err = framework.GetRemoteConnection()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		members, err = conn.GetClusterMembers()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(members).NotTo(gomega.BeEmpty())
	})

	snapshotAndRestoreArgs := []any{
		func(instanceType api.InstanceType, pool string, stopped bool) {
			skipUnlessPool(pool)
			member := members[0]

			fingerprint := containerFingerprint
			if instanceType == api.InstanceTypeVM {
				fingerprint = vmFingerprint
			}

			ginkgo.By(fmt.Sprintf("Launching a %s on the %q pool, targeted at %q", instanceType, pool, member))
			instance, err := launchSnapshotRestoreInstance(conn, "e2e-snapshot-restore", member, instanceType, pool, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Seeding integrity data")
			var seeded lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				seeded, err = lxd.SeedIntegrityData(conn, instance)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			if stopped {
				ginkgo.By("Stopping the instance")
				err = lxd.EnsureInstanceState(conn, instance, api.Stopped)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				gomega.Eventually(func(g gomega.Gomega) {
					status, err := lxd.GetInstanceStatus(conn, instance)
					g.Expect(err).NotTo(gomega.HaveOccurred())
					g.Expect(status).To(gomega.Equal(api.Stopped.String()))
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			}

			ginkgo.By("Creating snapshot snap0")
			ginkgo.DeferCleanup(lxd.DeleteInstanceSnapshot, conn, instance, "snap0")

			err = lxd.CreateInstanceSnapshot(conn, instance, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			if stopped {
				err = lxd.EnsureInstanceState(conn, instance, api.Running)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				gomega.Eventually(func(g gomega.Gomega) {
					status, err := lxd.GetInstanceStatus(conn, instance)
					g.Expect(err).NotTo(gomega.HaveOccurred())
					g.Expect(status).To(gomega.Equal(api.Running.String()))
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			}

			ginkgo.By("Modifying the payload and deleting the marker file")
			var mutated lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				mutated, err = lxd.MutateIntegrityData(conn, instance)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(mutated).NotTo(gomega.Equal(seeded))

			gomega.Eventually(func(g gomega.Gomega) {
				err := lxd.DeleteIntegrityMarker(conn, instance)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			if stopped {
				ginkgo.By("Stopping the instance")
				err = lxd.EnsureInstanceState(conn, instance, api.Stopped)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				gomega.Eventually(func(g gomega.Gomega) {
					status, err := lxd.GetInstanceStatus(conn, instance)
					g.Expect(err).NotTo(gomega.HaveOccurred())
					g.Expect(status).To(gomega.Equal(api.Stopped.String()))
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			}

			ginkgo.By("Restoring the instance to snap0")
			err = lxd.RestoreInstanceSnapshot(conn, instance, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, instance, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, instance)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Verifying the data matches the snapshot")
			var restored lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				restored, err = lxd.ReadIntegrityFingerprint(conn, instance)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(restored).To(gomega.Equal(seeded))
		},
		ginkgo.Entry("when the instance is a running container on the remote pool", api.InstanceTypeContainer, lxd.RemotePool, false),
		ginkgo.Entry("when the instance is a stopped container on the remote pool", api.InstanceTypeContainer, lxd.RemotePool, true),
		ginkgo.Entry("when the instance is a running container on the local pool", api.InstanceTypeContainer, lxd.LocalPool, false),
		ginkgo.Entry("when the instance is a stopped container on the local pool", api.InstanceTypeContainer, lxd.LocalPool, true),
	}

	if !framework.SkipLaunchVMs() {
		snapshotAndRestoreArgs = append(snapshotAndRestoreArgs,
			ginkgo.Entry("when the instance is a running VM on the remote pool", api.InstanceTypeVM, lxd.RemotePool, false),
			ginkgo.Entry("when the instance is a stopped VM on the remote pool", api.InstanceTypeVM, lxd.RemotePool, true),
			ginkgo.Entry("when the instance is a running VM on the local pool", api.InstanceTypeVM, lxd.LocalPool, false),
			ginkgo.Entry("when the instance is a stopped VM on the local pool", api.InstanceTypeVM, lxd.LocalPool, true),
		)
	}

	ginkgo.DescribeTable("snapshot and restore instance data", snapshotAndRestoreArgs...)

	restoreConfigArgs := []any{
		func(instanceType api.InstanceType, pool string) {
			skipUnlessPool(pool)
			member := members[0]

			fingerprint := containerFingerprint
			if instanceType == api.InstanceTypeVM {
				fingerprint = vmFingerprint
			}

			ginkgo.By(fmt.Sprintf("Launching a %s on the %q pool, targeted at %q", instanceType, pool, member))
			instance, err := launchSnapshotRestoreInstance(conn, "e2e-snapshot-restore", member, instanceType, pool, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By(fmt.Sprintf("Setting %s=before and creating snapshot snap0", snapshotConfigKey))
			err = lxd.SetInstanceConfig(conn, instance, snapshotConfigKey, "before")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.DeferCleanup(lxd.DeleteInstanceSnapshot, conn, instance, "snap0")

			err = lxd.CreateInstanceSnapshot(conn, instance, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By(fmt.Sprintf("Setting %s=after", snapshotConfigKey))
			err = lxd.SetInstanceConfig(conn, instance, snapshotConfigKey, "after")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Restoring the instance to snap0")
			err = lxd.RestoreInstanceSnapshot(conn, instance, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			value, err := lxd.GetInstanceConfig(conn, instance, snapshotConfigKey)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(value).To(gomega.Equal("before"))
		},
		ginkgo.Entry("when the instance is a container", api.InstanceTypeContainer, lxd.RemotePool),
	}

	if !framework.SkipLaunchVMs() {
		restoreConfigArgs = append(restoreConfigArgs, ginkgo.Entry("when the instance is a VM", api.InstanceTypeVM, lxd.RemotePool))
	}

	ginkgo.DescribeTable("restore instance configuration from a snapshot", restoreConfigArgs...)

	multipleSnapshotsArgs := []any{
		func(instanceType api.InstanceType, pool string) {
			skipUnlessPool(pool)
			member := members[0]

			fingerprint := containerFingerprint
			if instanceType == api.InstanceTypeVM {
				fingerprint = vmFingerprint
			}

			ginkgo.By(fmt.Sprintf("Launching a %s on the %q pool, targeted at %q", instanceType, pool, member))
			instance, err := launchSnapshotRestoreInstance(conn, "e2e-snapshot-restore", member, instanceType, pool, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			snapshots := []string{"snap0", "snap1", "snap2"}
			fingerprints := make([]lxd.Fingerprint, len(snapshots))

			for i, snapshot := range snapshots {
				ginkgo.By("Writing integrity data and creating snapshot " + snapshot)
				if i == 0 {
					gomega.Eventually(func(g gomega.Gomega) {
						var err error
						fingerprints[i], err = lxd.SeedIntegrityData(conn, instance)
						g.Expect(err).NotTo(gomega.HaveOccurred())
					}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
				} else {
					gomega.Eventually(func(g gomega.Gomega) {
						var err error
						fingerprints[i], err = lxd.MutateIntegrityData(conn, instance)
						g.Expect(err).NotTo(gomega.HaveOccurred())
					}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
					gomega.Expect(fingerprints[i]).NotTo(gomega.Equal(fingerprints[i-1]))
				}

				ginkgo.DeferCleanup(lxd.DeleteInstanceSnapshot, conn, instance, snapshot)

				err := lxd.CreateInstanceSnapshot(conn, instance, snapshot)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
			}

			for _, i := range []int{1, 0, 2} {
				ginkgo.By(fmt.Sprintf("Restoring the instance to %s and verifying its data", snapshots[i]))
				err := lxd.RestoreInstanceSnapshot(conn, instance, snapshots[i])
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				err = lxd.EnsureInstanceState(conn, instance, api.Running)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				gomega.Eventually(func(g gomega.Gomega) {
					status, err := lxd.GetInstanceStatus(conn, instance)
					g.Expect(err).NotTo(gomega.HaveOccurred())
					g.Expect(status).To(gomega.Equal(api.Running.String()))
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				var got lxd.Fingerprint
				gomega.Eventually(func(g gomega.Gomega) {
					var err error
					got, err = lxd.ReadIntegrityFingerprint(conn, instance)
					g.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
				gomega.Expect(got).To(gomega.Equal(fingerprints[i]))
			}

			ginkgo.By("Deleting snap1")
			err = lxd.DeleteInstanceSnapshot(conn, instance, "snap1")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			names, err := lxd.GetInstanceSnapshotNames(conn, instance)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).To(gomega.ConsistOf("snap0", "snap2"))
		},
		ginkgo.Entry("when the instance is a container", api.InstanceTypeContainer, lxd.RemotePool),
	}

	if !framework.SkipLaunchVMs() {
		multipleSnapshotsArgs = append(multipleSnapshotsArgs, ginkgo.Entry("when the instance is a VM", api.InstanceTypeVM, lxd.RemotePool))
	}

	ginkgo.DescribeTable("manage multiple snapshots", multipleSnapshotsArgs...)

	ginkgo.Context("when the snapshot operation is invalid", func() {
		ginkgo.It("rejects restoring a nonexistent snapshot", func() {
			skipUnlessPool(lxd.RemotePool)
			member := members[0]

			ginkgo.By(fmt.Sprintf("Launching a container on the %q pool, targeted at %q", lxd.RemotePool, member))
			instance, err := launchSnapshotRestoreInstance(conn, "e2e-snapshot-restore", member, api.InstanceTypeContainer, lxd.RemotePool, containerFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Restoring the instance to a nonexistent snapshot")
			err = lxd.RestoreInstanceSnapshot(conn, instance, "nonexistent")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("rejects creating a snapshot with a duplicate name", func() {
			skipUnlessPool(lxd.RemotePool)
			member := members[0]

			ginkgo.By(fmt.Sprintf("Launching a container on the %q pool, targeted at %q", lxd.RemotePool, member))
			instance, err := launchSnapshotRestoreInstance(conn, "e2e-snapshot-restore", member, api.InstanceTypeContainer, lxd.RemotePool, containerFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.DeferCleanup(lxd.DeleteInstanceSnapshot, conn, instance, "snap0")

			ginkgo.By("Creating snapshot snap0")
			err = lxd.CreateInstanceSnapshot(conn, instance, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Creating a duplicate snapshot named snap0")
			err = lxd.CreateInstanceSnapshot(conn, instance, "snap0")
			gomega.Expect(err).To(gomega.HaveOccurred())
		})
	})
})
