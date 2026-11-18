package scenarios

import (
	"fmt"

	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// storageVolumeSize is the smallest volume size confirmed to work.
const storageVolumeSize = "16MiB"

// volumeMountPath is where a volume is mounted inside an instance in the base lifecycle and rename
// tests (the copy test below uses its own distinct paths, since it mounts two volumes at once).
const volumeMountPath = "/mnt/volume"

// markerFilePath is where every volume's marker file is written/read from, once mounted.
const markerFilePath = volumeMountPath + "/marker.txt"

// volumeMountDevice is the disk device name every volume is attached under.
const volumeMountDevice = "testvolume"

// launchStorageTestInstance launches a container targeted at member, with devices (if non-nil)
// attached from its very first boot and registers its cleanup.
func launchStorageTestInstance(conn *lxd.Connection, prefix, member, fingerprint string, devices map[string]map[string]string) (string, error) {
	name := lxd.RandomInstanceName(prefix)

	ginkgo.DeferCleanup(lxd.DeleteInstance, conn, name)

	err := lxd.LaunchInstance(conn, lxd.Spec{
		Name:        name,
		Type:        api.InstanceTypeContainer,
		Target:      member,
		Fingerprint: fingerprint,
		Profile:     framework.ProfileName,
		Devices:     devices,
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

var _ = ginkgo.Describe("Storage lifecycle", ginkgo.Label("risk-low", "builtin"), func() {
	var (
		conn                 *lxd.Connection
		containerFingerprint string
		members              []string
	)

	ginkgo.BeforeEach(func() {
		p, err := framework.GetProvisioner()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		containerFingerprint, _, err = p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		conn, err = framework.GetRemoteConnection()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		members, err = conn.GetClusterMembers()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(members).NotTo(gomega.BeEmpty())
	})

	ginkgo.DescribeTable("create, attach, reattach, delete volumes",
		func(pool string, clustered bool) {
			memberA := members[0]
			memberB := members[0]
			if clustered && len(members) > 1 {
				memberB = members[1]
			}

			volume := lxd.RandomVolumeName("e2e-vol-")
			volumeTarget := ""
			if !clustered {
				volumeTarget = memberA
			}

			ginkgo.By(fmt.Sprintf("Creating a custom filesystem volume on %q", pool))
			ginkgo.DeferCleanup(lxd.DeleteVolume, conn, pool, volume)

			err := lxd.CreateVolume(conn, pool, volume, volumeTarget, storageVolumeSize)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			names, err := lxd.GetVolumeNames(conn, pool)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).To(gomega.ContainElement(volume))

			ginkgo.By("Starting instance-a with the volume attached, writing a marker file")
			instanceA, err := launchStorageTestInstance(conn, "e2e-storage-a-", memberA, containerFingerprint, map[string]map[string]string{
				volumeMountDevice: lxd.DiskDeviceConfig(pool, volume, volumeMountPath),
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			marker, err := lxd.WriteMarkerFile(conn, instanceA, markerFilePath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Stopping instance-a, detaching the volume, attaching it to instance-b, starting it")
			err = lxd.EnsureInstanceState(conn, instanceA, api.Stopped)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DetachVolumeFromInstance(conn, instanceA, volumeMountDevice)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			instanceB, err := launchStorageTestInstance(conn, "e2e-storage-b-", memberB, containerFingerprint, map[string]map[string]string{
				volumeMountDevice: lxd.DiskDeviceConfig(pool, volume, volumeMountPath),
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			got, err := lxd.ReadMarkerFile(conn, instanceB, markerFilePath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(got).To(gomega.Equal(marker))

			ginkgo.By("Stopping instance-b, detaching the volume, and deleting it")
			err = lxd.EnsureInstanceState(conn, instanceB, api.Stopped)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DetachVolumeFromInstance(conn, instanceB, volumeMountDevice)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DeleteVolume(conn, pool, volume)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			names, err = lxd.GetVolumeNames(conn, pool)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).NotTo(gomega.ContainElement(volume))
		},
		ginkgo.Entry("when storage backend is local (per-node)", "local", false),
		ginkgo.Entry("when storage backend is remote (clustered)", "remote", true),
	)

	ginkgo.DescribeTable("rename volumes",
		func(pool string, clustered bool) {
			member := members[0]

			oldName := lxd.RandomVolumeName("e2e-vol-")
			volumeTarget := ""
			if !clustered {
				volumeTarget = member
			}

			currentName := oldName
			ginkgo.DeferCleanup(func() error {
				return lxd.DeleteVolume(conn, pool, currentName)
			})

			err := lxd.CreateVolume(conn, pool, oldName, volumeTarget, storageVolumeSize)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			instance, err := launchStorageTestInstance(conn, "e2e-storage-rn-", member, containerFingerprint, map[string]map[string]string{
				volumeMountDevice: lxd.DiskDeviceConfig(pool, oldName, volumeMountPath),
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			marker, err := lxd.WriteMarkerFile(conn, instance, markerFilePath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, instance, api.Stopped)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DetachVolumeFromInstance(conn, instance, volumeMountDevice)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Renaming the volume to a new random name")
			newName := lxd.RandomVolumeName("e2e-vol-renamed-")
			err = lxd.RenameVolume(conn, pool, oldName, newName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			currentName = newName

			names, err := lxd.GetVolumeNames(conn, pool)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).NotTo(gomega.ContainElement(oldName))
			gomega.Expect(names).To(gomega.ContainElement(newName))

			ginkgo.By("Attaching the renamed volume to an instance and starting it")
			err = lxd.AttachVolumeToInstance(conn, pool, newName, instance, volumeMountDevice, volumeMountPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, instance, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, instance)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			got, err := lxd.ReadMarkerFile(conn, instance, markerFilePath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(got).To(gomega.Equal(marker))
		},
		ginkgo.Entry("when storage backend is local (per-node)", "local", false),
		ginkgo.Entry("when storage backend is remote (clustered)", "remote", true),
	)

	ginkgo.Context("move volumes", func() {
		ginkgo.It("moves a volume from local storage into clustered storage", func() {
			originMember := members[0]
			otherMember := members[0]
			if len(members) > 1 {
				otherMember = members[1]
			}

			name := lxd.RandomVolumeName("e2e-vol-")
			currentPool := "local"

			ginkgo.DeferCleanup(func() error {
				return lxd.DeleteVolume(conn, currentPool, name)
			})

			err := lxd.CreateVolume(conn, "local", name, originMember, storageVolumeSize)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			instance, err := launchStorageTestInstance(conn, "e2e-storage-mv-", originMember, containerFingerprint, map[string]map[string]string{
				volumeMountDevice: lxd.DiskDeviceConfig("local", name, volumeMountPath),
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			marker, err := lxd.WriteMarkerFile(conn, instance, markerFilePath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, instance, api.Stopped)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DetachVolumeFromInstance(conn, instance, volumeMountDevice)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Moving the volume from local to remote")
			err = lxd.MoveVolumeToPool(conn, "local", name, "remote", name)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			currentPool = "remote"

			localNames, err := lxd.GetVolumeNames(conn, "local")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(localNames).NotTo(gomega.ContainElement(name))

			remoteNames, err := lxd.GetVolumeNames(conn, "remote")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(remoteNames).To(gomega.ContainElement(name))

			ginkgo.By("Attaching it to an instance on a different member and starting it")
			otherInstance, err := launchStorageTestInstance(conn, "e2e-storage-mv-dst-", otherMember, containerFingerprint, map[string]map[string]string{
				volumeMountDevice: lxd.DiskDeviceConfig("remote", name, volumeMountPath),
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			got, err := lxd.ReadMarkerFile(conn, otherInstance, markerFilePath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(got).To(gomega.Equal(marker))
		})
	})

	ginkgo.Context("copy volumes", func() {
		ginkgo.It("copies a volume, leaving the original intact", func() {
			member := members[0]

			original := lxd.RandomVolumeName("e2e-vol-")
			ginkgo.DeferCleanup(lxd.DeleteVolume, conn, "remote", original)

			err := lxd.CreateVolume(conn, "remote", original, "", storageVolumeSize)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			const originalDevice = "original"
			const originalPath = "/mnt/original"

			instance, err := launchStorageTestInstance(conn, "e2e-storage-cp-", member, containerFingerprint, map[string]map[string]string{
				originalDevice: lxd.DiskDeviceConfig("remote", original, originalPath),
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			originalMarkerPath := originalPath + "/marker.txt"
			marker, err := lxd.WriteMarkerFile(conn, instance, originalMarkerPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, instance, api.Stopped)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DetachVolumeFromInstance(conn, instance, originalDevice)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Copying the volume to a new random name, same pool")
			copyName := lxd.RandomVolumeName("e2e-vol-copy-")
			ginkgo.DeferCleanup(lxd.DeleteVolume, conn, "remote", copyName)

			err = lxd.CopyVolume(conn, "remote", original, copyName)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			names, err := lxd.GetVolumeNames(conn, "remote")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).To(gomega.ContainElement(original))
			gomega.Expect(names).To(gomega.ContainElement(copyName))

			ginkgo.By("Attaching both to the same instance under different devices")
			const copyDevice = "copy"
			const copyPath = "/mnt/copy"

			err = lxd.AttachVolumeToInstance(conn, "remote", original, instance, originalDevice, originalPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.AttachVolumeToInstance(conn, "remote", copyName, instance, copyDevice, copyPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.EnsureInstanceState(conn, instance, api.Running)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, instance)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			copyMarkerPath := copyPath + "/marker.txt"

			originalContent, err := lxd.ReadMarkerFile(conn, instance, originalMarkerPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(originalContent).To(gomega.Equal(marker))

			copyContent, err := lxd.ReadMarkerFile(conn, instance, copyMarkerPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(copyContent).To(gomega.Equal(marker))

			ginkgo.By("Updating content on the copy and confirming the original is unaffected")
			updated, err := lxd.WriteMarkerFile(conn, instance, copyMarkerPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(updated).NotTo(gomega.Equal(marker))

			originalContent, err = lxd.ReadMarkerFile(conn, instance, originalMarkerPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(originalContent).To(gomega.Equal(marker))

			err = lxd.EnsureInstanceState(conn, instance, api.Stopped)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DetachVolumeFromInstance(conn, instance, originalDevice)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			err = lxd.DetachVolumeFromInstance(conn, instance, copyDevice)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		})
	})
})
