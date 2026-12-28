package scenarios

import (
	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// aclNamePrefix is the resource prefix used for all resources created in this test.
const aclNamePrefix = "e2e-acl-"

var _ = ginkgo.Describe("Network ACL", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, func() {
	var network, profileName, aclName string
	var instanceA, instanceB string

	ginkgo.BeforeAll(func() {
		caps, err := framework.GetNetworkCapabilities()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		if !caps.OVN {
			ginkgo.Skip("No OVN uplink network available on this deployment")
		}

		conn, err := framework.GetRemoteConnection()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		p, err := framework.GetProvisioner()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		containerFingerprint, _, err := p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		ginkgo.By("Creating a dedicated OVN network and profile for the probed instances")
		network = lxd.RandomNetworkName(aclNamePrefix)
		gomega.Expect(p.EnsureNetwork(network, true)).To(gomega.Succeed())
		ginkgo.DeferCleanup(p.EnsureNetwork, network, false)

		profileName = lxd.RandomProfileName(aclNamePrefix)
		gomega.Expect(p.EnsureProfile(profileName, network, true)).To(gomega.Succeed())
		ginkgo.DeferCleanup(p.EnsureProfile, profileName, network, false)

		members, err := conn.GetClusterMembers()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(len(members)).To(gomega.BeNumerically(">=", 2))

		ginkgo.By("Picking two distinct cluster members for instance-a and instance-b")
		picked := framework.PickDistinctMembers(members, 2)
		memberA, memberB := picked[0], picked[1]

		ginkgo.By("Launching instance-a and instance-b on the dedicated network")
		instanceA = lxd.RandomInstanceName(aclNamePrefix + "a-")
		gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
			Name:        instanceA,
			Type:        api.InstanceTypeContainer,
			Target:      memberA,
			Fingerprint: containerFingerprint,
			Profile:     profileName,
		})).To(gomega.Succeed())
		ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceA)

		instanceB = lxd.RandomInstanceName(aclNamePrefix + "b-")
		gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
			Name:        instanceB,
			Type:        api.InstanceTypeContainer,
			Target:      memberB,
			Fingerprint: containerFingerprint,
			Profile:     profileName,
		})).To(gomega.Succeed())
		ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceB)

		ginkgo.By("Confirming instance-b can reach instance-a before any ACL is attached")
		gomega.Eventually(func(gm gomega.Gomega) {
			ipv4, err := lxd.GetInstanceIPv4(conn, instanceA)
			gm.Expect(err).NotTo(gomega.HaveOccurred())
			gm.Expect(ipv4).NotTo(gomega.BeEmpty())

			_, err = lxd.ProbeAddressReachability(conn, instanceB, ipv4)
			gm.Expect(err).NotTo(gomega.HaveOccurred())
		}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

		ginkgo.By("Creating an empty network ACL and attaching it to the network with a default-reject ingress posture")
		aclName = lxd.RandomACLName(aclNamePrefix)
		gomega.Expect(lxd.CreateNetworkACL(conn, aclName)).To(gomega.Succeed())
		ginkgo.DeferCleanup(lxd.DeleteNetworkACL, conn, aclName)

		gomega.Expect(lxd.AttachNetworkACL(conn, network, aclName)).To(gomega.Succeed())
		ginkgo.DeferCleanup(lxd.DetachNetworkACL, conn, network)
	})

	ginkgo.When("an ACL with a default-reject ingress posture is attached to the network", func() {
		ginkgo.It("blocks previously-working traffic between instances", func() {
			conn, err := framework.GetRemoteConnection()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming instance-b can no longer reach instance-a")
			gomega.Eventually(func(gm gomega.Gomega) {
				_, err := lxd.ProbeAddressReachability(conn, instanceB, ipv4A)
				gm.Expect(err).To(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
		})
	})

	ginkgo.When("an explicit allow rule is added for the probed traffic", func() {
		ginkgo.It("permits that traffic again", func() {
			conn, err := framework.GetRemoteConnection()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Adding an ingress rule allowing SSH")
			gomega.Expect(lxd.UpdateNetworkACLIngress(conn, aclName, []api.NetworkACLRule{
				{
					Action:          "allow",
					Protocol:        "tcp",
					DestinationPort: "22",
					State:           "enabled",
				},
			})).To(gomega.Succeed())

			ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming instance-b can reach instance-a over SSH again")
			gomega.Eventually(func(gm gomega.Gomega) {
				_, err := lxd.ProbeAddressReachability(conn, instanceB, ipv4A)
				gm.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
		})
	})

	ginkgo.When("the allow rule is removed", func() {
		ginkgo.It("blocks the traffic again under the default-reject posture", func() {
			conn, err := framework.GetRemoteConnection()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Clearing the ACL's ingress rules")
			gomega.Expect(lxd.UpdateNetworkACLIngress(conn, aclName, nil)).To(gomega.Succeed())

			ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming instance-b can no longer reach instance-a")
			gomega.Eventually(func(gm gomega.Gomega) {
				_, err := lxd.ProbeAddressReachability(conn, instanceB, ipv4A)
				gm.Expect(err).To(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
		})
	})

	ginkgo.When("the ACL is detached and deleted", func() {
		ginkgo.It("traffic is unrestricted again and the ACL no longer exists", func() {
			conn, err := framework.GetRemoteConnection()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Detaching the ACL from the network")
			gomega.Expect(lxd.DetachNetworkACL(conn, network)).To(gomega.Succeed())

			ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming instance-b can reach instance-a again")
			gomega.Eventually(func(gm gomega.Gomega) {
				_, err := lxd.ProbeAddressReachability(conn, instanceB, ipv4A)
				gm.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Deleting the ACL and confirming it no longer appears in the ACL list")
			gomega.Expect(lxd.DeleteNetworkACL(conn, aclName)).To(gomega.Succeed())

			names, err := lxd.GetNetworkACLNames(conn)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).NotTo(gomega.ContainElement(aclName))
		})
	})
})
