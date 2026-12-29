package scenarios

import (
	"time"

	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/environment"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// crossProjectUnreachableTimeout bounds how long the negative reachability check below keeps
// re-probing to confirm the two instances stay unreachable from each other, rather than merely
// checking once.
const crossProjectUnreachableTimeout = 10 * time.Second

var _ = ginkgo.Describe("Project Isolation", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, func() {
	// connA/instanceA live in the suite-wide "e2e-testing" project (project A). connB/instanceB
	// live in a dedicated, spec-owned project (project B) created below, with its own OVN
	// network, so the two projects' instances are never reachable from each other by default.
	var connA, connB *lxd.Connection
	var instanceA, instanceB string
	var isolationProject, isolationNetwork string
	var provisionerB *environment.Provisioner

	ginkgo.BeforeAll(func() {
		caps, err := framework.GetNetworkCapabilities()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		if !caps.OVN {
			ginkgo.Skip("No OVN uplink network available on this deployment")
		}

		p, err := framework.GetProvisioner()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		containerFingerprintA, _, err := p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		connA, err = framework.GetRemoteConnection()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		ginkgo.By("Creating a dedicated second project with its own OVN network")
		isolationProject = lxd.RandomProjectName("e2e-isolation-")

		err = p.EnsureProject(isolationProject, true)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		// Registered before the network/profile cleanups below so that it runs last (DeferCleanup
		// is LIFO): LXD refuses to delete a project that still holds a network, profile, or
		// instance.
		ginkgo.DeferCleanup(p.EnsureProject, isolationProject, false)

		connB, err = framework.ConnectProject(isolationProject)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		provisionerB = environment.New(connB)

		isolationNetwork = lxd.RandomNetworkName("e2e-isolation-")
		gomega.Expect(provisionerB.EnsureNetwork(isolationNetwork, true)).To(gomega.Succeed())
		ginkgo.DeferCleanup(provisionerB.EnsureNetwork, isolationNetwork, false)

		gomega.Expect(provisionerB.EnsureProfile(framework.ProfileName, isolationNetwork, true)).To(gomega.Succeed())
		ginkgo.DeferCleanup(provisionerB.EnsureProfile, framework.ProfileName, isolationNetwork, false)

		containerFingerprintB, _, err := provisionerB.EnsureBaseImages(isolationProject, framework.SkipLaunchVMs())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		members, err := connA.GetClusterMembers()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(members).NotTo(gomega.BeEmpty())
		member := members[0]

		ginkgo.By("Launching one instance in each project")
		instanceA = lxd.RandomInstanceName("e2e-isolation-a-")
		err = lxd.LaunchInstance(connA, lxd.Spec{
			Name:        instanceA,
			Type:        api.InstanceTypeContainer,
			Target:      member,
			Fingerprint: containerFingerprintA,
			Profile:     framework.ProfileName,
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(lxd.DeleteInstance, connA, instanceA)

		instanceB = lxd.RandomInstanceName("e2e-isolation-b-")
		err = lxd.LaunchInstance(connB, lxd.Spec{
			Name:        instanceB,
			Type:        api.InstanceTypeContainer,
			Target:      member,
			Fingerprint: containerFingerprintB,
			Profile:     framework.ProfileName,
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(lxd.DeleteInstance, connB, instanceB)

		ginkgo.By("Confirming both instances are running with an IPv4 address")
		for conn, name := range map[*lxd.Connection]string{connA: instanceA, connB: instanceB} {
			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, name)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))

				ipv4, err := lxd.GetInstanceIPv4(conn, name)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(ipv4).NotTo(gomega.BeEmpty())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
		}
	})

	ginkgo.When("listing instances", func() {
		ginkgo.It("project A's instance list excludes project B's instance, and vice versa", func() {
			ginkgo.By("Confirming project A's instance list excludes project B's instance")
			namesA, err := lxd.GetInstanceNames(connA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(namesA).NotTo(gomega.ContainElement(instanceB))

			ginkgo.By("Confirming project B's instance list excludes project A's instance")
			namesB, err := lxd.GetInstanceNames(connB)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(namesB).NotTo(gomega.ContainElement(instanceA))
		})
	})

	ginkgo.When("probing across projects", func() {
		ginkgo.It("instances cannot reach each other over their separate dedicated OVN networks", func() {
			ginkgo.By("Getting project A's instance IPv4 address")
			ipv4A, err := lxd.GetInstanceIPv4(connA, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(ipv4A).NotTo(gomega.BeEmpty())

			ginkgo.By("Confirming project B's instance cannot reach project A's instance")
			gomega.Consistently(func(g gomega.Gomega) {
				_, err := lxd.ProbeAddressReachability(connB, instanceB, ipv4A)
				g.Expect(err).To(gomega.HaveOccurred())
			}).WithTimeout(crossProjectUnreachableTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
		})
	})

	ginkgo.When("project B is deleted", func() {
		ginkgo.It("project A's instance is unaffected", func() {
			p, err := framework.GetProvisioner()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Tearing down project B's instance, images, profile, and network")
			gomega.Expect(lxd.DeleteInstance(connB, instanceB)).To(gomega.Succeed())
			gomega.Expect(environment.New(connB).DeleteAllImages(isolationProject)).To(gomega.Succeed())
			gomega.Expect(provisionerB.EnsureProfile(framework.ProfileName, isolationNetwork, false)).To(gomega.Succeed())
			gomega.Expect(provisionerB.EnsureNetwork(isolationNetwork, false)).To(gomega.Succeed())

			ginkgo.By("Deleting project B")
			gomega.Expect(p.EnsureProject(isolationProject, false)).To(gomega.Succeed())

			ginkgo.By("Confirming project A's instance is still running and listed")
			status, err := lxd.GetInstanceStatus(connA, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(status).To(gomega.Equal(api.Running.String()))

			namesA, err := lxd.GetInstanceNames(connA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(namesA).To(gomega.ContainElement(instanceA))
		})
	})
})
