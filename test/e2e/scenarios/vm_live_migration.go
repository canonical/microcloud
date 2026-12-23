package scenarios

import (
	"fmt"
	"strings"
	"time"

	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// liveMigrationMarkerPath is where every live-migration test VM's marker file is written/read
// from, to confirm its root disk data survives the move intact.
const liveMigrationMarkerPath = "/root/marker.txt"

// agentProbeExecTimeout bounds each poll of the lxd-agent readiness check in
// launchLiveMigrationVM.
const agentProbeExecTimeout = 1 * time.Minute

// launchLiveMigrationVM launches a VM targeted at member with migration.stateful enabled, waits
// for it to be running and for its lxd-agent to be reachable, and registers its cleanup.
func launchLiveMigrationVM(conn *lxd.Connection, member, fingerprint string) (string, error) {
	name := lxd.RandomInstanceName("e2e-live-migration-")

	ginkgo.DeferCleanup(lxd.DeleteInstance, conn, name)

	err := lxd.LaunchInstance(conn, lxd.Spec{
		Name:        name,
		Type:        api.InstanceTypeVM,
		Target:      member,
		Fingerprint: fingerprint,
		Profile:     framework.ProfileName,
		Config: map[string]string{
			"migration.stateful": "true",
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

	// The instance being "Running" only means the VM has started booting: the lxd-agent inside
	// it can take longer to come up, so wait for it to actually be reachable before handing
	// the VM back to the caller.
	gomega.Eventually(func(g gomega.Gomega) {
		_, _, rc, err := lxd.ExecInInstanceOn(conn.Server(), name, []string{"true"}, nil, agentProbeExecTimeout)
		g.Expect(err).NotTo(gomega.HaveOccurred())
		g.Expect(rc).To(gomega.Equal(0))
	}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

	return name, nil
}

var _ = ginkgo.Describe("VM Live Migration", ginkgo.Ordered, func() {
	var (
		conn                 *lxd.Connection
		containerFingerprint string
		vmFingerprint        string
		members              []string
	)

	ginkgo.BeforeAll(func() {
		if framework.SkipLaunchVMs() {
			ginkgo.Skip("VM launches are disabled on this testbed")
		}

		p, err := framework.GetProvisioner()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		containerFingerprint, vmFingerprint, err = p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		conn, err = framework.GetRemoteConnection()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		members, err = conn.GetClusterMembers()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		if len(members) < 2 {
			ginkgo.Skip("Need at least 2 cluster members for live migration")
		}
	})

	ginkgo.When("the destination pool has enough free space", ginkgo.Label("risk-low", "builtin"), func() {
		ginkgo.It("migrates the running VM without stopping it", func() {
			origin := members[0]
			target := members[1]

			ginkgo.By("Launching a stateful VM on " + origin)
			instance, err := launchLiveMigrationVM(conn, origin, vmFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Writing a marker file to the VM's root disk")
			marker, err := lxd.WriteMarkerFile(conn, instance, liveMigrationMarkerPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By(fmt.Sprintf("Live migrating %s from %s to %s", instance, origin, target))
			err = lxd.MigrateInstance(conn, instance, target)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming the VM is still running on the new member")
			status, err := lxd.GetInstanceStatus(conn, instance)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(status).To(gomega.Equal(api.Running.String()))

			ginkgo.By("Confirming the VM's root disk data survived the move")
			// As with the initial boot, the lxd-agent needs a moment to reconnect over the new
			// host's own vsock/virtio channel after the move completes, so poll for it rather
			// than exec'ing immediately.
			gomega.Eventually(func(g gomega.Gomega) {
				got, err := lxd.ReadMarkerFile(conn, instance, liveMigrationMarkerPath)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(got).To(gomega.Equal(marker))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Confirming the VM is reachable after the move")
			ipv4, err := lxd.GetInstanceIPv4(conn, instance)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(ipv4).NotTo(gomega.BeEmpty())
		})
	})

	ginkgo.When("the destination pool is near full", ginkgo.Label("risk-high", "builtin", "stress-test"), func() {
		ginkgo.BeforeEach(func() {
			skipUnlessPool(lxd.RemotePool)

			ginkgo.By("Measuring the remote pool's current capacity")
			resources, err := lxd.GetStoragePoolResources(conn, lxd.RemotePool)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			// fillBytes aims to meaningfully reduce the remote pool's free space, without risking
			// pushing the underlying Ceph OSDs past their own "nearfull"/"full" safety ratios.
			// Those ratios are enforced cluster-wide (shared by every pool backed by the same
			// OSDs, not just this one), and once tripped, Ceph refuses writes clusterwide (not
			// just to this pool) until space is freed again -- which is far more disruptive than
			// this test warrants. So this deliberately targets a conservative fraction of the
			// pool's *current free space* rather than its reported Total, with a hard cap as an
			// extra safety margin.
			const targetUsageFraction = 0.6
			const maxFillFraction = 0.5 // of current free space, as an extra safety cap

			total := int64(resources.Space.Total)
			used := int64(resources.Space.Used)
			free := total - used

			fillBytes := int64(float64(total)*targetUsageFraction) - used

			maxFillBytes := int64(float64(free) * maxFillFraction)
			if fillBytes > maxFillBytes {
				fillBytes = maxFillBytes
			}

			gomega.Expect(fillBytes).To(gomega.BeNumerically(">", 0), "The remote pool is already close to its target usage")

			ginkgo.By("Creating a filler volume sized to hold that much data")
			fillerVolume := lxd.RandomVolumeName("e2e-filler-")
			ginkgo.DeferCleanup(lxd.DeleteVolume, conn, lxd.RemotePool, fillerVolume)

			err = lxd.CreateVolume(conn, lxd.RemotePool, fillerVolume, "", fmt.Sprintf("%dB", fillBytes))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			fillerInstance := lxd.RandomInstanceName("e2e-filler-")
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, fillerInstance)

			const fillerDevice = "filler"
			const fillerMountPath = "/mnt/filler"

			err = lxd.LaunchInstance(conn, lxd.Spec{
				Name:        fillerInstance,
				Type:        api.InstanceTypeContainer,
				Target:      members[0],
				Fingerprint: containerFingerprint,
				Profile:     framework.ProfileName,
				Devices: map[string]map[string]string{
					fillerDevice: lxd.DiskDeviceConfig(lxd.RemotePool, fillerVolume, fillerMountPath),
				},
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Writing real data into the filler volume to reduce the remote pool's free space")
			// This scenario is intentionally excluded from CI (see the stress-test label) since
			// writing enough data to meaningfully reduce a real deployment's free space can take
			// a long time, especially with the direct I/O FillFile uses to avoid OOM-killing
			// itself (see FillFile's own doc comment).
			const fillTimeout = 45 * time.Minute

			err = lxd.FillFile(conn, fillerInstance, fillerMountPath+"/filler.bin", fillBytes, fillTimeout)
			if err != nil && !strings.Contains(err.Error(), "No space left on device") {
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
			}

			resources, err = lxd.GetStoragePoolResources(conn, lxd.RemotePool)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			// minimumUsageFraction is a conservative floor confirming the pool is now meaningfully
			// more constrained than its default near-empty test state, while staying below
			// targetUsageFraction to tolerate the ENOSPC scenario above.
			const minimumUsageFraction = 0.45

			usage := float64(resources.Space.Used) / float64(resources.Space.Total)
			gomega.Expect(usage).To(gomega.BeNumerically(">=", minimumUsageFraction), "The remote pool did not reach a meaningfully constrained usage level")
		})

		ginkgo.It("still migrates the running VM successfully", func() {
			origin := members[0]
			target := members[1]

			ginkgo.By("Launching a stateful VM on " + origin)
			instance, err := launchLiveMigrationVM(conn, origin, vmFingerprint)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Writing a marker file to the VM's root disk")
			marker, err := lxd.WriteMarkerFile(conn, instance, liveMigrationMarkerPath)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By(fmt.Sprintf("Live migrating %s from %s to %s", instance, origin, target))
			err = lxd.MigrateInstance(conn, instance, target)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming the VM is still running on the new member")
			status, err := lxd.GetInstanceStatus(conn, instance)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(status).To(gomega.Equal(api.Running.String()))

			ginkgo.By("Confirming the VM's root disk data survived the move")
			// As with the initial boot, the lxd-agent needs a moment to reconnect over the new
			// host's own vsock/virtio channel after the move completes, so poll for it rather
			// than exec'ing immediately.
			gomega.Eventually(func(g gomega.Gomega) {
				got, err := lxd.ReadMarkerFile(conn, instance, liveMigrationMarkerPath)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(got).To(gomega.Equal(marker))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Confirming the VM is reachable after the move")
			ipv4, err := lxd.GetInstanceIPv4(conn, instance)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(ipv4).NotTo(gomega.BeEmpty())
		})
	})
})
