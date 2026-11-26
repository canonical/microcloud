package scenarios

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// exportBackupName is the name of the backup created for every export.
const exportBackupName = "backup0"

// exportBackupAttemptTimeout bounds a single download attempt, so a stuck connection is aborted
// and retried rather than left to hang indefinitely.
const exportBackupAttemptTimeout = 5 * time.Minute

// exportBackupTimeout bounds how long a backup download is retried for, tolerating a few stuck or
// dropped attempts on top of however long the download itself takes.
const exportBackupTimeout = 15 * time.Minute

// otherMember returns a cluster member other than member, or member itself if there is no other.
func otherMember(members []string, member string) string {
	for _, m := range members {
		if m != member {
			return m
		}
	}

	return member
}

// launchExportInstance launches an instance of instanceType targeted at member, with its root
// disk on pool, and registers its cleanup.
func launchExportInstance(conn *lxd.Connection, prefix, member string, instanceType api.InstanceType, pool, fingerprint string) (string, error) {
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

var _ = ginkgo.Describe("Instance export and import", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, func() {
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

	withSnapshotsArgs := []any{
		func(instanceType api.InstanceType, pool string) {
			skipUnlessPool(pool)
			member := members[0]

			fingerprint := containerFingerprint
			if instanceType == api.InstanceTypeVM {
				fingerprint = vmFingerprint
			}

			ginkgo.By(fmt.Sprintf("Launching a %s on the %q pool, targeted at %q", instanceType, pool, member))
			source, err := launchExportInstance(conn, "e2e-export-src-", member, instanceType, pool, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Seeding integrity data and creating snapshot snap0")
			var seeded lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				seeded, err = lxd.SeedIntegrityData(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			err = lxd.CreateInstanceSnapshot(conn, source, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Modifying the data after the snapshot")
			var mutated lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				mutated, err = lxd.MutateIntegrityData(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(mutated).NotTo(gomega.Equal(seeded))

			ginkgo.By("Creating a backup and exporting it to a file")
			err = lxd.CreateInstanceBackup(conn, source, exportBackupName, lxd.BackupOptions{Compression: "gzip"})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			ginkgo.DeferCleanup(lxd.DeleteInstanceBackup, conn, source, exportBackupName)

			path := filepath.Join(ginkgo.GinkgoT().TempDir(), source+".tar.gz")

			gomega.Eventually(func(g gomega.Gomega) {
				err := lxd.ExportInstanceBackup(conn, source, exportBackupName, path, exportBackupAttemptTimeout)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(exportBackupTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Verifying the export file is a non-empty gzip archive")
			content, err := os.ReadFile(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(len(content)).To(gomega.BeNumerically(">", 2))
			gomega.Expect(content[:2]).To(gomega.Equal([]byte{0x1f, 0x8b}))

			// Delete the source instance so we can import the backup instance.
			ginkgo.By("Verifying the source instance is unchanged, then deleting it")
			var fingerprint2 lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				fingerprint2, err = lxd.ReadIntegrityFingerprint(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(fingerprint2).To(gomega.Equal(mutated))

			err = lxd.DeleteInstance(conn, source)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			target := otherMember(members, member)
			imported := lxd.RandomInstanceName("e2e-export-dst-")

			ginkgo.By(fmt.Sprintf("Importing the backup into the %q pool on %q", pool, target))
			err = lxd.ImportInstanceBackup(conn, path, imported, pool, target, nil)
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, imported)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, imported, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Verifying the imported data matches the source")
			var restored lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				restored, err = lxd.ReadIntegrityFingerprint(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(restored).To(gomega.Equal(mutated))

			names, err := lxd.GetInstanceSnapshotNames(conn, imported)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).To(gomega.ConsistOf("snap0"))

			ginkgo.By("Restoring the imported instance to snap0 and verifying its data")
			err = lxd.RestoreInstanceSnapshot(conn, imported, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, imported, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				restored, err = lxd.ReadIntegrityFingerprint(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(restored).To(gomega.Equal(seeded))
		},
		ginkgo.Entry("when the instance is a container on the remote pool", api.InstanceTypeContainer, lxd.RemotePool),
		ginkgo.Entry("when the instance is a container on the local pool", api.InstanceTypeContainer, lxd.LocalPool),
	}

	if !framework.SkipLaunchVMs() {
		withSnapshotsArgs = append(withSnapshotsArgs,
			ginkgo.Entry("when the instance is a VM on the remote pool", api.InstanceTypeVM, lxd.RemotePool),
			ginkgo.Entry("when the instance is a VM on the local pool", api.InstanceTypeVM, lxd.LocalPool),
		)
	}

	ginkgo.DescribeTable("export and import an instance with snapshots", withSnapshotsArgs...)

	withoutSnapshotsArgs := []any{
		func(instanceType api.InstanceType, pool string) {
			skipUnlessPool(pool)
			member := members[0]

			fingerprint := containerFingerprint
			if instanceType == api.InstanceTypeVM {
				fingerprint = vmFingerprint
			}

			ginkgo.By(fmt.Sprintf("Launching a %s on the %q pool, targeted at %q", instanceType, pool, member))
			source, err := launchExportInstance(conn, "e2e-export-src-", member, instanceType, pool, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Seeding integrity data and creating snapshot snap0")
			gomega.Eventually(func(g gomega.Gomega) {
				_, err := lxd.SeedIntegrityData(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			err = lxd.CreateInstanceSnapshot(conn, source, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Modifying the data after the snapshot")
			var mutated lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				mutated, err = lxd.MutateIntegrityData(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Creating an instance-only backup and exporting it to a file")
			err = lxd.CreateInstanceBackup(conn, source, exportBackupName, lxd.BackupOptions{Compression: "gzip", InstanceOnly: true})
			ginkgo.DeferCleanup(lxd.DeleteInstanceBackup, conn, source, exportBackupName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			path := filepath.Join(ginkgo.GinkgoT().TempDir(), source+".tar.gz")

			gomega.Eventually(func(g gomega.Gomega) {
				err := lxd.ExportInstanceBackup(conn, source, exportBackupName, path, exportBackupAttemptTimeout)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(exportBackupTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			// Delete the source instance so we can import the backup instance.
			ginkgo.By("Verifying the source instance is unchanged, then deleting it")
			var fingerprint2 lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				fingerprint2, err = lxd.ReadIntegrityFingerprint(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(fingerprint2).To(gomega.Equal(mutated))

			err = lxd.DeleteInstance(conn, source)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			target := otherMember(members, member)
			imported := lxd.RandomInstanceName("e2e-export-dst-")

			ginkgo.By(fmt.Sprintf("Importing the backup into the %q pool on %q", pool, target))
			err = lxd.ImportInstanceBackup(conn, path, imported, pool, target, nil)
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, imported)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, imported, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Verifying the imported data matches the source and has no snapshots")
			var restored lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				restored, err = lxd.ReadIntegrityFingerprint(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(restored).To(gomega.Equal(mutated))

			names, err := lxd.GetInstanceSnapshotNames(conn, imported)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).To(gomega.BeEmpty())
		},
		ginkgo.Entry("when the instance is a container on the remote pool", api.InstanceTypeContainer, lxd.RemotePool),
		ginkgo.Entry("when the instance is a container on the local pool", api.InstanceTypeContainer, lxd.LocalPool),
	}

	if !framework.SkipLaunchVMs() {
		withoutSnapshotsArgs = append(withoutSnapshotsArgs,
			ginkgo.Entry("when the instance is a VM on the remote pool", api.InstanceTypeVM, lxd.RemotePool),
			ginkgo.Entry("when the instance is a VM on the local pool", api.InstanceTypeVM, lxd.LocalPool),
		)
	}

	ginkgo.DescribeTable("export and import an instance without snapshots", withoutSnapshotsArgs...)

	optimizedStorageArgs := []any{
		func(instanceType api.InstanceType, poolName string) {
			skipUnlessPool(poolName)
			member := members[0]

			pool, _, err := conn.Server().GetStoragePool(poolName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			if pool.Driver != "zfs" && pool.Driver != "btrfs" {
				ginkgo.Skip(fmt.Sprintf("Optimized storage is not supported by the %q driver", pool.Driver))
			}

			fingerprint := containerFingerprint
			if instanceType == api.InstanceTypeVM {
				fingerprint = vmFingerprint
			}

			ginkgo.By(fmt.Sprintf("Launching a %s on the %q pool, targeted at %q", instanceType, poolName, member))
			source, err := launchExportInstance(conn, "e2e-export-src-", member, instanceType, poolName, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Seeding integrity data and creating snapshot snap0")
			var seeded lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				seeded, err = lxd.SeedIntegrityData(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			err = lxd.CreateInstanceSnapshot(conn, source, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Modifying the data after the snapshot")
			var mutated lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				mutated, err = lxd.MutateIntegrityData(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(mutated).NotTo(gomega.Equal(seeded))

			ginkgo.By("Creating an optimized backup and exporting it to a file")
			err = lxd.CreateInstanceBackup(conn, source, exportBackupName, lxd.BackupOptions{Compression: "gzip", OptimizedStorage: true})
			ginkgo.DeferCleanup(lxd.DeleteInstanceBackup, conn, source, exportBackupName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			path := filepath.Join(ginkgo.GinkgoT().TempDir(), source+".tar.gz")

			gomega.Eventually(func(g gomega.Gomega) {
				err := lxd.ExportInstanceBackup(conn, source, exportBackupName, path, exportBackupAttemptTimeout)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(exportBackupTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			// Delete the source instance so we can import the backup instance.
			ginkgo.By("Verifying the source instance is unchanged, then deleting it")
			var fingerprint2 lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				fingerprint2, err = lxd.ReadIntegrityFingerprint(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(fingerprint2).To(gomega.Equal(mutated))

			err = lxd.DeleteInstance(conn, source)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			target := otherMember(members, member)
			imported := lxd.RandomInstanceName("e2e-export-dst-")

			ginkgo.By(fmt.Sprintf("Importing the backup into the %q pool on %q", poolName, target))
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, imported)

			err = lxd.ImportInstanceBackup(conn, path, imported, poolName, target, nil)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, imported, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Verifying the imported data matches the source")
			var restored lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				restored, err = lxd.ReadIntegrityFingerprint(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(restored).To(gomega.Equal(mutated))

			names, err := lxd.GetInstanceSnapshotNames(conn, imported)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).To(gomega.ConsistOf("snap0"))

			ginkgo.By("Restoring the imported instance to snap0 and verifying its data")
			err = lxd.RestoreInstanceSnapshot(conn, imported, "snap0")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, imported, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				restored, err = lxd.ReadIntegrityFingerprint(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(restored).To(gomega.Equal(seeded))
		},
		ginkgo.Entry("when the instance is a container on the local pool", api.InstanceTypeContainer, lxd.LocalPool),
	}

	if !framework.SkipLaunchVMs() {
		optimizedStorageArgs = append(optimizedStorageArgs, ginkgo.Entry("when the instance is a VM on the local pool", api.InstanceTypeVM, lxd.LocalPool))
	}

	ginkgo.DescribeTable("export and import an instance using optimized storage", optimizedStorageArgs...)

	differentPoolArgs := []any{
		func(instanceType api.InstanceType, pool, targetPool string) {
			skipUnlessPool(targetPool)
			member := members[0]

			fingerprint := containerFingerprint
			if instanceType == api.InstanceTypeVM {
				fingerprint = vmFingerprint
			}

			ginkgo.By(fmt.Sprintf("Launching a %s on the %q pool, targeted at %q", instanceType, pool, member))
			source, err := launchExportInstance(conn, "e2e-export-src-", member, instanceType, pool, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Seeding integrity data")
			var seeded lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				seeded, err = lxd.SeedIntegrityData(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Creating a backup and exporting it to a file")
			err = lxd.CreateInstanceBackup(conn, source, exportBackupName, lxd.BackupOptions{Compression: "gzip"})
			ginkgo.DeferCleanup(lxd.DeleteInstanceBackup, conn, source, exportBackupName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			path := filepath.Join(ginkgo.GinkgoT().TempDir(), source+".tar.gz")

			gomega.Eventually(func(g gomega.Gomega) {
				err := lxd.ExportInstanceBackup(conn, source, exportBackupName, path, exportBackupAttemptTimeout)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(exportBackupTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			// Delete the source instance so we can import the backup instance.
			ginkgo.By("Verifying the source instance is unchanged, then deleting it")
			var fingerprint2 lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				fingerprint2, err = lxd.ReadIntegrityFingerprint(conn, source)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(fingerprint2).To(gomega.Equal(seeded))

			err = lxd.DeleteInstance(conn, source)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			target := otherMember(members, member)
			imported := lxd.RandomInstanceName("e2e-export-dst-")

			ginkgo.By(fmt.Sprintf("Importing the backup into the %q pool on %q", targetPool, target))
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, imported)

			err = lxd.ImportInstanceBackup(conn, path, imported, targetPool, target, nil)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, imported, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By(fmt.Sprintf("Verifying the root disk is on the %q pool", targetPool))
			inst, _, err := conn.Server().GetInstance(imported)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(inst.ExpandedDevices["root"]["pool"]).To(gomega.Equal(targetPool))

			ginkgo.By("Verifying the imported data matches the source")
			var restored lxd.Fingerprint
			gomega.Eventually(func(g gomega.Gomega) {
				var err error
				restored, err = lxd.ReadIntegrityFingerprint(conn, imported)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			gomega.Expect(restored).To(gomega.Equal(seeded))
		},
		ginkgo.Entry("when moving a container from the remote pool to the local pool", api.InstanceTypeContainer, lxd.RemotePool, lxd.LocalPool),
		ginkgo.Entry("when moving a container from the local pool to the remote pool", api.InstanceTypeContainer, lxd.LocalPool, lxd.RemotePool),
	}

	if !framework.SkipLaunchVMs() {
		differentPoolArgs = append(differentPoolArgs,
			ginkgo.Entry("when moving a VM from the remote pool to the local pool", api.InstanceTypeVM, lxd.RemotePool, lxd.LocalPool),
			ginkgo.Entry("when moving a VM from the local pool to the remote pool", api.InstanceTypeVM, lxd.LocalPool, lxd.RemotePool),
		)
	}

	ginkgo.DescribeTable("import an instance into a different storage pool", differentPoolArgs...)

	ginkgo.When("the import is invalid", func() {
		ginkgo.It("rejects importing with a name that already exists", func() {
			skipUnlessPool(lxd.RemotePool)
			member := members[0]

			ginkgo.By(fmt.Sprintf("Launching a container on the %q pool, targeted at %q", lxd.RemotePool, member))
			source, err := launchExportInstance(conn, "e2e-export-src-", member, api.InstanceTypeContainer, lxd.RemotePool, containerFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Creating a backup and exporting it to a file")
			err = lxd.CreateInstanceBackup(conn, source, exportBackupName, lxd.BackupOptions{Compression: "gzip"})
			ginkgo.DeferCleanup(lxd.DeleteInstanceBackup, conn, source, exportBackupName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			path := filepath.Join(ginkgo.GinkgoT().TempDir(), source+".tar.gz")

			gomega.Eventually(func(g gomega.Gomega) {
				err := lxd.ExportInstanceBackup(conn, source, exportBackupName, path, exportBackupAttemptTimeout)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(exportBackupTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Importing the backup under the source instance's own name")
			err = lxd.ImportInstanceBackup(conn, path, source, lxd.RemotePool, "", nil)
			gomega.Expect(err).To(gomega.HaveOccurred())
		})

		ginkgo.It("rejects a truncated backup file without leaving a partial instance", func() {
			skipUnlessPool(lxd.RemotePool)
			member := members[0]

			ginkgo.By(fmt.Sprintf("Launching a container on the %q pool, targeted at %q", lxd.RemotePool, member))
			source, err := launchExportInstance(conn, "e2e-export-src-", member, api.InstanceTypeContainer, lxd.RemotePool, containerFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Creating a backup and exporting it to a file")
			err = lxd.CreateInstanceBackup(conn, source, exportBackupName, lxd.BackupOptions{Compression: "gzip"})
			ginkgo.DeferCleanup(lxd.DeleteInstanceBackup, conn, source, exportBackupName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			path := filepath.Join(ginkgo.GinkgoT().TempDir(), source+".tar.gz")

			gomega.Eventually(func(g gomega.Gomega) {
				err := lxd.ExportInstanceBackup(conn, source, exportBackupName, path, exportBackupAttemptTimeout)
				g.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(exportBackupTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Truncating the export file to half its size")
			info, err := os.Stat(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = os.Truncate(path, info.Size()/2)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			name := lxd.RandomInstanceName("e2e-export-dst-")
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, name)

			ginkgo.By("Importing the truncated file")
			err = lxd.ImportInstanceBackup(conn, path, name, lxd.RemotePool, "", nil)
			gomega.Expect(err).To(gomega.HaveOccurred())

			names, err := lxd.GetInstanceNames(conn)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).NotTo(gomega.ContainElement(name))
		})
	})
})
