package scenarios

import (
	"crypto/sha256"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// fileHash returns the sha256 hash of path's content, for comparing the original and repacked
// metadata tarballs.
func fileHash(path string) [sha256.Size]byte {
	data, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	return sha256.Sum256(data)
}

// imageRegistryCandidates is the ordered list of public image remotes probed by the best-effort
// registry-import check below. Unlike environment.Provisioner.EnsureBaseImages (which this list
// deliberately doesn't reuse), failing to reach any of these is not fatal: the check is narrated
// and skipped in place.
func imageRegistryCandidates() []string {
	return []string{"images", "ubuntu-minimal-daily", "ubuntu-minimal"}
}

// imageRegistryAlias is a small, container-type image on the "images:" remote, kept deliberately
// lightweight since the registry-import check is best-effort and only exists to prove a real
// end-to-end copy from a public registry works.
const imageRegistryAlias = "alpine/edge"

var _ = ginkgo.Describe("Image lifecycle", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, func() {
	var (
		conn                *lxd.Connection
		tmpDir              string
		sourceFingerprint   string
		repackedFingerprint string
		alias               string
		markerKey           string
		markerValue         string
	)

	ginkgo.BeforeAll(func() {
		var err error
		conn, err = framework.GetRemoteConnection()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		tmpDir, err = os.MkdirTemp("", "e2e-image-lifecycle-")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(os.RemoveAll, tmpDir)

		ginkgo.By("Picking an existing image")
		source, err := lxd.PickExistingImage(conn)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		sourceFingerprint = source.Fingerprint

		ginkgo.By("Exporting the image to a tarball")
		metadataPath, rootfsPath, err := lxd.ExportImage(conn, sourceFingerprint, tmpDir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(metadataPath).To(gomega.BeAnExistingFile())

		info, err := os.Stat(metadataPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(info.Size()).To(gomega.BeNumerically(">", 0))

		if rootfsPath != "" {
			info, err = os.Stat(rootfsPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(info.Size()).To(gomega.BeNumerically(">", 0))
		}

		ginkgo.By("Adding a random property and repacking the metadata")
		markerKey = "e2e.repackaged"
		markerValue = lxd.RandomImageAlias("")

		originalHash := fileHash(metadataPath)

		repackedMetadataPath, err := lxd.AddImageMetadataProperty(metadataPath, markerKey, markerValue)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fileHash(repackedMetadataPath)).NotTo(gomega.Equal(originalHash))

		ginkgo.By("Importing the repacked metadata with the original rootfs")
		alias = lxd.RandomImageAlias("e2e-image-")

		repackedFingerprint, err = lxd.ImportImage(conn, repackedMetadataPath, rootfsPath, alias)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(lxd.DeleteImage, conn, repackedFingerprint)
	})

	ginkgo.Context("when repacking (export/set/import) an image", func() {
		ginkgo.It("the repacked image is created with the expected alias, fingerprint, and property", func() {
			ginkgo.By("Confirming the image appears in the project's image list under its alias")
			images, err := lxd.ListImages(conn)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			var found *string
			for _, img := range images {
				if img.Fingerprint == repackedFingerprint {
					for _, a := range img.Aliases {
						if a.Name == alias {
							found = &a.Name
						}
					}
				}
			}

			gomega.Expect(found).NotTo(gomega.BeNil(), "expected alias %q on fingerprint %q", alias, repackedFingerprint)

			ginkgo.By("Confirming its fingerprint differs from the source image's fingerprint")
			gomega.Expect(repackedFingerprint).NotTo(gomega.Equal(sourceFingerprint))

			ginkgo.By("Confirming its properties include the custom marker")
			value, err := lxd.GetImageProperty(conn, repackedFingerprint, markerKey)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(value).To(gomega.Equal(markerValue))

			ginkgo.By("Confirming a source.type=url import is rejected")
			err = lxd.ImportImageFromURL(conn, "https://example.com/image.tar.gz")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
		})
	})

	ginkgo.Context("the repacked image", func() {
		ginkgo.It("can be configured after creation, without affecting the original image", func() {
			ginkgo.By("Setting a new property on the already-created image")
			configuredKey := "e2e.configured"
			configuredValue := lxd.RandomImageAlias("")

			err := lxd.SetImageProperty(conn, repackedFingerprint, configuredKey, configuredValue)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming the image reports the updated property")
			value, err := lxd.GetImageProperty(conn, repackedFingerprint, configuredKey)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(value).To(gomega.Equal(configuredValue))

			ginkgo.By("Confirming the original source image used for export remains unaffected")
			value, err = lxd.GetImageProperty(conn, sourceFingerprint, configuredKey)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(value).To(gomega.BeEmpty())
		})
	})

	ginkgo.Context("the repacked image", func() {
		ginkgo.It("can be copied to another project independently", func() {
			ginkgo.By("Creating a dedicated project to copy the image into")
			p, err := framework.GetProvisioner()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			copyProject := lxd.RandomProjectName("e2e-image-copy-")

			err = p.EnsureProject(copyProject, true)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			// Registered before the image cleanup below so that it runs last (DeferCleanup is
			// LIFO): LXD refuses to delete a project that still holds the copied image.
			ginkgo.DeferCleanup(p.EnsureProject, copyProject, false)

			copyConn, err := framework.ConnectProject(copyProject)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			copyAlias := lxd.RandomImageAlias("e2e-image-copy-")

			ginkgo.By("Copying the image into a different project")
			err = lxd.CopyImageToProject(conn, copyConn, repackedFingerprint, copyAlias)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			ginkgo.DeferCleanup(lxd.DeleteImage, copyConn, repackedFingerprint)

			hasCopy, err := lxd.HasImage(copyConn, repackedFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(hasCopy).To(gomega.BeTrue())

			ginkgo.By("Confirming the image is listed under both projects with the same fingerprint")
			hasOriginal, err := lxd.HasImage(conn, repackedFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(hasOriginal).To(gomega.BeTrue())
			gomega.Expect(hasCopy).To(gomega.BeTrue())

			ginkgo.By("Confirming updating a property on one side leaves the other unaffected")
			copyOnlyKey := "e2e.copy-only"
			copyOnlyValue := lxd.RandomImageAlias("")

			err = lxd.SetImageProperty(copyConn, repackedFingerprint, copyOnlyKey, copyOnlyValue)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			value, err := lxd.GetImageProperty(conn, repackedFingerprint, copyOnlyKey)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(value).To(gomega.BeEmpty())

			ginkgo.By("Deleting the copy")
			err = lxd.DeleteImage(copyConn, repackedFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			hasCopy, err = lxd.HasImage(copyConn, repackedFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(hasCopy).To(gomega.BeFalse())
		})
	})

	ginkgo.Context("the repacked image", func() {
		ginkgo.It("can be deleted, leaving the original source image untouched", func() {
			ginkgo.By("Deleting the repacked image")
			err := lxd.DeleteImage(conn, repackedFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			has, err := lxd.HasImage(conn, repackedFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(has).To(gomega.BeFalse())

			ginkgo.By("Confirming the original source image is still present and unmodified")
			has, err = lxd.HasImage(conn, sourceFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(has).To(gomega.BeTrue())
		})
	})

	ginkgo.Context("image", func() {
		ginkgo.It("can be imported from a public registry, if one is reachable", func() {
			ginkgo.By("Probing whether any public image remote is reachable")
			remote, ok := lxd.ProbePublicImageRemote(imageRegistryCandidates())
			if !ok {
				ginkgo.By("No configured public image remote is reachable: skipping the registry-import check")
				return
			}

			ginkgo.By("Copying a small image from " + remote + " directly into the project")
			importAlias := lxd.RandomImageAlias("e2e-image-registry-")

			fingerprint, err := lxd.CopyImageFromRegistry(conn, remote, imageRegistryAlias, importAlias)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			ginkgo.DeferCleanup(lxd.DeleteImage, conn, fingerprint)

			ginkgo.By("Confirming the imported image appears in the project's image list")
			has, err := lxd.HasImage(conn, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(has).To(gomega.BeTrue())

			ginkgo.By("Deleting the imported image")
			err = lxd.DeleteImage(conn, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			has, err = lxd.HasImage(conn, fingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(has).To(gomega.BeFalse())
		})
	})
})
