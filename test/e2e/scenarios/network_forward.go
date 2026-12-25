package scenarios

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/canonical/lxd/shared"
	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
	netcidr "github.com/canonical/microcloud/microcloud/test/e2e/framework/network"
)

// forwardNamePrefix is used for the dedicated network, profile, and instances created below, so
// leftover resources from a failed run are easy to recognize.
const forwardNamePrefix = "e2e-fwd-"

// forwardUnreachableTimeout bounds how long the negative reachability checks below keep re-probing
// to confirm a port stays unreachable, rather than merely checking once.
const forwardUnreachableTimeout = 10 * time.Second

// forwardListenHostOctet is the fixed host octet used for every forward scenario's listen address,
// clear of both the network's gateway (.1) and its narrowed DHCP range (.200-.210).
const forwardListenHostOctet = 220

// getInternalForwardListenAddress returns a free address inside network's own subnet, suitable as
// an internal forward listen address requiring no uplink configuration.
func getInternalForwardListenAddress(conn *lxd.Connection, network string) (string, error) {
	net, err := lxd.GetNetwork(conn, network)
	if err != nil {
		return "", err
	}

	return netcidr.IPv4AddressAt(net.Config["ipv4.address"], forwardListenHostOctet)
}

// getExternalForwardListenAddress returns a free address inside the first CIDR subnet listed in
// the uplink network's ipv4.routes, suitable as an external forward listen address reachable
// outside the dedicated network's own subnet.
func getExternalForwardListenAddress(conn *lxd.Connection, network string) (string, error) {
	uplink, err := lxd.GetUplinkNetwork(conn)
	if err != nil {
		return "", err
	}

	routes := shared.SplitNTrimSpace(uplink.Config["ipv4.routes"], ",", -1, true)
	if len(routes) == 0 {
		return "", fmt.Errorf("Cannot find any ipv4.routes configured on uplink network %q", lxd.OVNUplink)
	}

	route := routes[0]

	_, routeNet, err := net.ParseCIDR(route)
	if err != nil {
		return "", fmt.Errorf("Cannot parse uplink network %q's ipv4.routes entry %q: %w", lxd.OVNUplink, route, err)
	}

	var gateway string

	gatewayIP, _, err := net.ParseCIDR(uplink.Config["ipv4.gateway"])
	if err == nil && routeNet.Contains(gatewayIP) {
		gateway = gatewayIP.String()
	}

	var ranges []string

	for _, r := range shared.SplitNTrimSpace(uplink.Config["ipv4.ovn.ranges"], ",", -1, true) {
		start, _, ok := strings.Cut(r, "-")
		if !ok {
			continue
		}

		if routeNet.Contains(net.ParseIP(start)) {
			ranges = append(ranges, r)
		}
	}

	return netcidr.FirstFreeIPv4(route, gateway, ranges)
}

var _ = ginkgo.DescribeTableSubtree("Network Forward",
	func(kind string, getListenAddress func(conn *lxd.Connection, network string) (string, error)) {
		var network, profileName, listenAddr string
		var instanceA, instanceB string

		ginkgo.BeforeAll(func() {
			caps, err := framework.GetNetworkCapabilities()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			if !caps.OVN {
				ginkgo.Skip("No OVN uplink network available on this deployment")
			}

			if kind == "external" && !caps.UplinkRoutes {
				ginkgo.Skip("External listen addresses require ipv4.routes configured on the " +
					"uplink network; not configured by a default MicroCloud deployment")
			}

			conn, err := framework.GetRemoteConnection()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			p, err := framework.GetProvisioner()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			containerFingerprint, _, err := p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Creating a dedicated OVN network and profile for the probed instances")
			network = lxd.RandomNetworkName(forwardNamePrefix)
			gomega.Expect(p.EnsureNetwork(network, true)).To(gomega.Succeed())
			ginkgo.DeferCleanup(p.EnsureNetwork, network, false)

			profileName = lxd.RandomProfileName(forwardNamePrefix)
			gomega.Expect(p.EnsureProfile(profileName, network, true)).To(gomega.Succeed())
			ginkgo.DeferCleanup(p.EnsureProfile, profileName, network, false)

			ginkgo.By("Narrowing the network's DHCP range so a fixed listen address stays free")
			net, err := lxd.GetNetwork(conn, network)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			start, end, err := netcidr.NarrowDHCPv4Range(net.Config["ipv4.address"])
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(lxd.SetNetworkConfigs(conn, network, map[string]string{
				"ipv4.dhcp.ranges": start + "-" + end,
			})).To(gomega.Succeed())

			members, err := conn.GetClusterMembers()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(len(members)).To(gomega.BeNumerically(">=", 2))

			ginkgo.By("Picking two distinct cluster members for instance-a and instance-b")
			picked := framework.PickDistinctMembers(members, 2)
			memberA, memberB := picked[0], picked[1]

			ginkgo.By("Launching instance-a and instance-b on the dedicated network")
			instanceA = lxd.RandomInstanceName(forwardNamePrefix + "a-")
			gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
				Name:        instanceA,
				Type:        api.InstanceTypeContainer,
				Target:      memberA,
				Fingerprint: containerFingerprint,
				Profile:     profileName,
			})).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceA)

			instanceB = lxd.RandomInstanceName(forwardNamePrefix + "b-")
			gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
				Name:        instanceB,
				Type:        api.InstanceTypeContainer,
				Target:      memberB,
				Fingerprint: containerFingerprint,
				Profile:     profileName,
			})).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceB)

			ginkgo.By("Confirming instance-a and instance-b are reachable before any forward exists")
			gomega.Eventually(func(gm gomega.Gomega) {
				ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
				gm.Expect(err).NotTo(gomega.HaveOccurred())
				gm.Expect(ipv4A).NotTo(gomega.BeEmpty())

				_, err = lxd.ProbeAddressReachability(conn, instanceB, ipv4A)
				gm.Expect(err).NotTo(gomega.HaveOccurred())

				ipv4B, err := lxd.GetInstanceIPv4(conn, instanceB)
				gm.Expect(err).NotTo(gomega.HaveOccurred())
				gm.Expect(ipv4B).NotTo(gomega.BeEmpty())

				_, err = lxd.ProbeAddressReachability(conn, instanceA, ipv4B)
				gm.Expect(err).NotTo(gomega.HaveOccurred())
			}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Creating a forward mapping two ports on one listen address to the two instances")
			listenAddr, err = getListenAddress(conn, network)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ipv4B, err := lxd.GetInstanceIPv4(conn, instanceB)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Expect(lxd.CreateNetworkForward(conn, network, listenAddr, []api.NetworkForwardPort{
				{Protocol: "tcp", ListenPort: "22", TargetPort: "22", TargetAddress: ipv4A},
				{Protocol: "tcp", ListenPort: "2222", TargetPort: "22", TargetAddress: ipv4B},
			})).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteNetworkForward, conn, network, listenAddr)
		})

		ginkgo.When("a forward maps two ports on one listen address to two different instances", func() {
			ginkgo.It("each port reaches its own mapped instance", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Confirming port 22 reaches instance-a")
				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbePortReachability(conn, instanceB, listenAddr, 22)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ginkgo.By("Confirming port 2222 reaches instance-b")
				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbePortReachability(conn, instanceA, listenAddr, 2222)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			})
		})

		ginkgo.When("one port's target is re-pointed to a new instance", func() {
			ginkgo.It("that port now reaches the new instance, the other port is unaffected", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				p, err := framework.GetProvisioner()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				containerFingerprint, _, err := p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				members, err := conn.GetClusterMembers()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Launching instance-c on the dedicated network")
				instanceC := lxd.RandomInstanceName(forwardNamePrefix + "c-")
				gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
					Name:        instanceC,
					Type:        api.InstanceTypeContainer,
					Target:      members[0],
					Fingerprint: containerFingerprint,
					Profile:     profileName,
				})).To(gomega.Succeed())
				ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceC)

				gomega.Eventually(func(gm gomega.Gomega) {
					ipv4C, err := lxd.GetInstanceIPv4(conn, instanceC)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
					gm.Expect(ipv4C).NotTo(gomega.BeEmpty())
				}).WithTimeout(connectivityTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ipv4C, err := lxd.GetInstanceIPv4(conn, instanceC)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Re-pointing port 2222's target from instance-b to instance-c")
				gomega.Expect(lxd.UpdateNetworkForwardPorts(conn, network, listenAddr, []api.NetworkForwardPort{
					{Protocol: "tcp", ListenPort: "22", TargetPort: "22", TargetAddress: ipv4A},
					{Protocol: "tcp", ListenPort: "2222", TargetPort: "22", TargetAddress: ipv4C},
				})).To(gomega.Succeed())

				ginkgo.By("Confirming port 2222 now reaches instance-c")
				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbePortReachability(conn, instanceB, listenAddr, 2222)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ginkgo.By("Confirming port 22 still reaches instance-a, unaffected")
				_, err = lxd.ProbePortReachability(conn, instanceB, listenAddr, 22)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
			})
		})

		ginkgo.When("a port mapping is removed", func() {
			ginkgo.It("that port stops working, the remaining port is unaffected", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Removing the port 2222 mapping, keeping port 22")
				gomega.Expect(lxd.UpdateNetworkForwardPorts(conn, network, listenAddr, []api.NetworkForwardPort{
					{Protocol: "tcp", ListenPort: "22", TargetPort: "22", TargetAddress: ipv4A},
				})).To(gomega.Succeed())

				ginkgo.By("Confirming port 2222 no longer works")
				gomega.Consistently(func(gm gomega.Gomega) {
					_, err := lxd.ProbePortReachability(conn, instanceB, listenAddr, 2222)
					gm.Expect(err).To(gomega.HaveOccurred())
				}).WithTimeout(forwardUnreachableTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ginkgo.By("Confirming port 22 still works")
				_, err = lxd.ProbePortReachability(conn, instanceB, listenAddr, 22)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
			})
		})

		ginkgo.When("the forward is deleted", func() {
			ginkgo.It("the remaining port stops working and the forward is gone", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Deleting the forward")
				gomega.Expect(lxd.DeleteNetworkForward(conn, network, listenAddr)).To(gomega.Succeed())

				ginkgo.By("Confirming port 22 no longer works")
				gomega.Consistently(func(gm gomega.Gomega) {
					_, err := lxd.ProbePortReachability(conn, instanceB, listenAddr, 22)
					gm.Expect(err).To(gomega.HaveOccurred())
				}).WithTimeout(forwardUnreachableTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

				ginkgo.By("Confirming the forward no longer appears in the network's forward list")
				addresses, err := lxd.GetNetworkForwardAddresses(conn, network)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(addresses).NotTo(gomega.ContainElement(listenAddr))
			})
		})
	},
	ginkgo.Entry("internal", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, "internal", getInternalForwardListenAddress),
	ginkgo.Entry("external", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, "external", getExternalForwardListenAddress),
)
