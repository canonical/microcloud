package scenarios

import (
	"fmt"
	"math/rand"
	"net"
	"time"

	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// narrowDHCPRange returns a small, fixed-size IPv4 range (".200"-".210") inside cidr's subnet,
// suitable for a network's ipv4.dhcp.ranges.
func narrowDHCPRange(cidr string) (start, end string, err error) {
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", "", fmt.Errorf("Cannot parse network address %q: %w", cidr, err)
	}

	ip4 := ip.To4()
	if ip4 == nil {
		return "", "", fmt.Errorf("Cannot use non-IPv4 network address %q", cidr)
	}

	base := ip4.Mask(ipNet.Mask)

	return fmt.Sprintf("%d.%d.%d.200", base[0], base[1], base[2]),
		fmt.Sprintf("%d.%d.%d.210", base[0], base[1], base[2]), nil
}

// allInterfacesDHCPConfig returns the instance Config needed for every NIC the instance ends up
// with (whatever the profile itself provides, plus anything attached via AddInstanceNIC) to
// actually acquire a DHCP address.
func allInterfacesDHCPConfig() map[string]string {
	return map[string]string{
		"cloud-init.network-config": lxd.AllInterfacesDHCPNetworkConfig,
	}
}

// addressInRange reports whether addr falls inside the inclusive IPv4 range [start, end], all
// three in the same /24.
func addressInRange(addr, start, end string) bool {
	a, s, e := net.ParseIP(addr).To4(), net.ParseIP(start).To4(), net.ParseIP(end).To4()
	if a == nil || s == nil || e == nil {
		return false
	}

	if a[0] != s[0] || a[1] != s[1] || a[2] != s[2] {
		return false
	}

	return a[3] >= s[3] && a[3] <= e[3]
}

// isIPv6Enabled reports whether network's effective config has IPv6 addressing enabled.
func isIPv6Enabled(network api.Network) bool {
	addr := network.Config["ipv6.address"]
	return addr != "" && addr != "none"
}

var _ = ginkgo.Describe("Network lifecycle", func() {
	ginkgo.Describe("OVN", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, func() {
		const namePrefix = "e2e-ovn-"

		var net1, net2 string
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

			ginkgo.By("Creating net1 and net2 as OVN networks")
			net1 = lxd.RandomNetworkName(namePrefix)
			net2 = lxd.RandomNetworkName(namePrefix)

			gomega.Expect(lxd.CreateOVNNetwork(conn, net1, lxd.OVNUplink, true)).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteNetwork, conn, net1)

			gomega.Expect(lxd.CreateOVNNetwork(conn, net2, lxd.OVNUplink, true)).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteNetwork, conn, net2)

			ginkgo.By("Waiting for both networks to report a Created state")
			for _, name := range []string{net1, net2} {
				gomega.Eventually(func(gm gomega.Gomega) {
					network, err := lxd.GetNetwork(conn, name)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
					gm.Expect(network.Status).To(gomega.Equal(api.NetworkStatusCreated))
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			}

			members, err := conn.GetClusterMembers()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(len(members)).To(gomega.BeNumerically(">=", 2))

			ginkgo.By("Picking two distinct cluster members for instance-a and instance-b")
			picked := framework.PickDistinctMembers(members, 2)
			memberA, memberB := picked[0], picked[1]

			ginkgo.By("Creating and starting instance-a with NICs on net1 and net2, on " + memberA)
			instanceA = lxd.RandomInstanceName(namePrefix + "lifecycle-")
			gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
				Name:        instanceA,
				Type:        api.InstanceTypeContainer,
				Target:      memberA,
				Fingerprint: containerFingerprint,
				Profile:     framework.ProfileName,
				Config:      allInterfacesDHCPConfig(),
			})).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceA)

			gomega.Expect(lxd.EnsureInstanceState(conn, instanceA, api.Stopped)).To(gomega.Succeed())
			gomega.Expect(lxd.AddInstanceNIC(conn, instanceA, "net1", net1)).To(gomega.Succeed())
			gomega.Expect(lxd.AddInstanceNIC(conn, instanceA, "net2", net2)).To(gomega.Succeed())
			gomega.Expect(lxd.EnsureInstanceState(conn, instanceA, api.Running)).To(gomega.Succeed())

			ginkgo.By("Creating and starting instance-b with a NIC on net1 and net2, on " + memberB)
			instanceB = lxd.RandomInstanceName(namePrefix + "lifecycle-")
			gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
				Name:        instanceB,
				Type:        api.InstanceTypeContainer,
				Target:      memberB,
				Fingerprint: containerFingerprint,
				Profile:     framework.ProfileName,
				Config:      allInterfacesDHCPConfig(),
			})).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceB)

			gomega.Expect(lxd.EnsureInstanceState(conn, instanceB, api.Stopped)).To(gomega.Succeed())
			gomega.Expect(lxd.AddInstanceNIC(conn, instanceB, "net1", net1)).To(gomega.Succeed())
			gomega.Expect(lxd.AddInstanceNIC(conn, instanceB, "net2", net2)).To(gomega.Succeed())
			gomega.Expect(lxd.EnsureInstanceState(conn, instanceB, api.Running)).To(gomega.Succeed())
		})

		ginkgo.When("networks are created", func() {
			ginkgo.It("both networks report a Created state", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				for _, name := range []string{net1, net2} {
					network, err := lxd.GetNetwork(conn, name)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(network.Status).To(gomega.Equal(api.NetworkStatusCreated))
				}
			})
		})

		ginkgo.When("instances are created and attached to the network", func() {
			ginkgo.It("both instances reach the Running state and acquire addresses", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Waiting for both instances to reach the Running state")
				for _, name := range []string{instanceA, instanceB} {
					gomega.Eventually(func(gm gomega.Gomega) {
						status, err := lxd.GetInstanceStatus(conn, name)
						gm.Expect(err).NotTo(gomega.HaveOccurred())
						gm.Expect(status).To(gomega.Equal(api.Running.String()))
					}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
				}

				ginkgo.By("Confirming instance-a acquires an IPv4 address on each of its NICs")
				for _, device := range []string{"net1", "net2"} {
					gomega.Eventually(func(gm gomega.Gomega) {
						ipv4, _, err := lxd.GetInstanceAddresses(conn, instanceA, device)
						gm.Expect(err).NotTo(gomega.HaveOccurred())
						gm.Expect(ipv4).NotTo(gomega.BeEmpty())
					}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
				}

				ginkgo.By("Confirming instance-b acquires an IPv4 address on each of its NICs")
				for _, device := range []string{"net1", "net2"} {
					gomega.Eventually(func(gm gomega.Gomega) {
						ipv4, _, err := lxd.GetInstanceAddresses(conn, instanceB, device)
						gm.Expect(err).NotTo(gomega.HaveOccurred())
						gm.Expect(ipv4).NotTo(gomega.BeEmpty())
					}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
				}

				net1Info, err := lxd.GetNetwork(conn, net1)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				net2Info, err := lxd.GetNetwork(conn, net2)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ipv6Enabled := isIPv6Enabled(net1Info) && isIPv6Enabled(net2Info)

				if !ipv6Enabled {
					ginkgo.By("net1/net2 report IPv6 as disabled: skipping IPv6 address assertions")

					return
				}

				ginkgo.By("net1/net2 report IPv6 as enabled: confirming both instances also acquire IPv6 addresses")

				for _, instance := range []string{instanceA, instanceB} {
					for _, device := range []string{"net1", "net2"} {
						gomega.Eventually(func(gm gomega.Gomega) {
							_, ipv6, err := lxd.GetInstanceAddresses(conn, instance, device)
							gm.Expect(err).NotTo(gomega.HaveOccurred())
							gm.Expect(ipv6).NotTo(gomega.BeEmpty())
						}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
					}
				}
			})
		})

		ginkgo.When("probing ipv4.address", func() {
			ginkgo.It("instance-b can reach instance-a over both networks", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("instance-b probes instance-a on its net1 address(es)")
				net1IPv4, _, err := lxd.GetInstanceAddresses(conn, instanceA, "net1")
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceB, net1IPv4)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ginkgo.By("instance-b probes instance-a on its net2 address(es)")
				net2IPv4, _, err := lxd.GetInstanceAddresses(conn, instanceA, "net2")
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceB, net2IPv4)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			})
		})

		ginkgo.When("changing ipv4.dhcp", func() {
			ginkgo.It("the new ipv4.dhcp.ranges on net2 takes effect for new instances", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				p, err := framework.GetProvisioner()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				containerFingerprint, _, err := p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				members, err := conn.GetClusterMembers()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Creating new instance-c with only a NIC on net2")
				instanceC := lxd.RandomInstanceName(namePrefix + "lifecycle-")

				gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
					Name:        instanceC,
					Type:        api.InstanceTypeContainer,
					Target:      members[rand.Intn(len(members))],
					Fingerprint: containerFingerprint,
					Profile:     framework.ProfileName,
					Config:      allInterfacesDHCPConfig(),
				})).To(gomega.Succeed())
				ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceC)

				gomega.Expect(lxd.EnsureInstanceState(conn, instanceC, api.Stopped)).To(gomega.Succeed())
				gomega.Expect(lxd.AddInstanceNIC(conn, instanceC, "net2", net2)).To(gomega.Succeed())

				ginkgo.By("Setting ipv4.dhcp.ranges on net2 to a narrow subrange and start instance-c")
				net2Info, err := lxd.GetNetwork(conn, net2)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				start, end, err := narrowDHCPRange(net2Info.Config["ipv4.address"])
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				updates := map[string]string{
					"ipv4.dhcp.ranges": fmt.Sprintf("%s-%s", start, end),
				}

				// LXD rejects config updates on an OVN network with IPv6 enabled when its uplink
				// has no IPv6; disable IPv6 on net2 alongside the change.
				if isIPv6Enabled(net2Info) {
					updates["ipv6.address"] = "none"
				}

				gomega.Expect(lxd.SetNetworkConfigs(conn, net2, updates)).To(gomega.Succeed())

				gomega.Expect(lxd.EnsureInstanceState(conn, instanceC, api.Running)).To(gomega.Succeed())

				ginkgo.By("Checking instance-c reaches Running with an IPv4 inside the narrowed range")

				var instanceCIPv4 string
				gomega.Eventually(func(gm gomega.Gomega) {
					status, err := lxd.GetInstanceStatus(conn, instanceC)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
					gm.Expect(status).To(gomega.Equal(api.Running.String()))

					ipv4, _, err := lxd.GetInstanceAddresses(conn, instanceC, "net2")
					gm.Expect(err).NotTo(gomega.HaveOccurred())
					gm.Expect(ipv4).NotTo(gomega.BeEmpty())
					instanceCIPv4 = ipv4
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				gomega.Expect(addressInRange(instanceCIPv4, start, end)).To(gomega.BeTrue(),
					"instance-c's address %q is not inside the narrowed range %s-%s", instanceCIPv4, start, end)

				ginkgo.By("Deleting the new instance-c")
				gomega.Expect(lxd.DeleteInstance(conn, instanceC)).To(gomega.Succeed())

				ginkgo.By("Checking its NIC is no longer counted against net2")
				names, err := lxd.GetInstanceNames(conn)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(names).NotTo(gomega.ContainElement(instanceC))
			})
		})

		ginkgo.When("detaching a NIC", func() {
			ginkgo.It("its address becomes unreachable", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Detaching instance-a's NIC on net2")
				net2IPv4, _, err := lxd.GetInstanceAddresses(conn, instanceA, "net2")
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(net2IPv4).NotTo(gomega.BeEmpty())
				gomega.Expect(lxd.RemoveInstanceNIC(conn, instanceA, "net2")).To(gomega.Succeed())

				ginkgo.By("Checking instance-a no longer reports an address on net2")
				gomega.Eventually(func(gm gomega.Gomega) {
					ipv4, _, err := lxd.GetInstanceAddresses(conn, instanceA, "net2")
					gm.Expect(err).NotTo(gomega.HaveOccurred())
					gm.Expect(ipv4).To(gomega.BeEmpty())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ginkgo.By("Checking instance-a's former net2 address(es) can no longer be reached from instance-b")
				gomega.Consistently(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceB, net2IPv4)
					gm.Expect(err).To(gomega.HaveOccurred())
				}).WithTimeout(10 * time.Second).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ginkgo.By("Checking instance-a's former net1 address(es) can still be reached from instance-b")
				net1IPv4, _, err := lxd.GetInstanceAddresses(conn, instanceA, "net1")
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceB, net1IPv4)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			})
		})

		ginkgo.When("networks and instances are deleted", func() {
			ginkgo.It("they are cleanly removed", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Deleting instance-a and instance-b")
				for _, instance := range []string{instanceA, instanceB} {
					gomega.Expect(lxd.DeleteInstance(conn, instance)).To(gomega.Succeed())
				}

				ginkgo.By("Deleting net1")
				gomega.Expect(lxd.DeleteNetwork(conn, net1)).To(gomega.Succeed())

				ginkgo.By("Deleting net2")
				gomega.Expect(lxd.DeleteNetwork(conn, net2)).To(gomega.Succeed())

				ginkgo.By("Checking net1 and net2 no longer appears in the network list")
				for _, net := range []string{net1, net2} {
					names, err := lxd.GetNetworkNames(conn)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(names).NotTo(gomega.ContainElement(net))
				}
			})
		})
	})
})
