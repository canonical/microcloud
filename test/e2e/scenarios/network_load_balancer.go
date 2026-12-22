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

// lbNamePrefix is used for the dedicated network, profile, and instances created below, so
// leftover resources from a failed run are easy to recognize.
const lbNamePrefix = "e2e-lb-"

// lbUnreachableTimeout bounds how long the negative reachability checks below keep re-probing to
// confirm the listen address stays unreachable, rather than merely checking once.
const lbUnreachableTimeout = 10 * time.Second

// lbListenHostOctet is the fixed host octet used for every load balancer scenario's listen
// address, clear of both the network's gateway (.1) and its narrowed DHCP range (.200-.210).
const lbListenHostOctet = 220

// getInternalLoadBalancerListenAddress returns a free address inside network's own subnet,
// suitable as an internal load balancer listen address requiring no uplink configuration.
func getInternalLoadBalancerListenAddress(conn *lxd.Connection, network string) (string, error) {
	net, err := lxd.GetNetwork(conn, network)
	if err != nil {
		return "", err
	}

	return netcidr.IPv4AddressAt(net.Config["ipv4.address"], lbListenHostOctet)
}

// getExternalLoadBalancerListenAddress returns a free address inside the first CIDR subnet listed
// in the uplink network's ipv4.routes, suitable as an external load balancer listen address
// reachable outside the dedicated network's own subnet.
func getExternalLoadBalancerListenAddress(conn *lxd.Connection, network string) (string, error) {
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

var _ = ginkgo.DescribeTableSubtree("Network Load Balancer",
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
			network = lxd.RandomNetworkName(lbNamePrefix)
			gomega.Expect(p.EnsureNetwork(network, true)).To(gomega.Succeed())
			ginkgo.DeferCleanup(p.EnsureNetwork, network, false)

			profileName = lxd.RandomProfileName(lbNamePrefix)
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
			instanceA = lxd.RandomInstanceName(lbNamePrefix + "a-")
			gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
				Name:        instanceA,
				Type:        api.InstanceTypeContainer,
				Target:      memberA,
				Fingerprint: containerFingerprint,
				Profile:     profileName,
			})).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceA)

			instanceB = lxd.RandomInstanceName(lbNamePrefix + "b-")
			gomega.Expect(lxd.LaunchInstance(conn, lxd.Spec{
				Name:        instanceB,
				Type:        api.InstanceTypeContainer,
				Target:      memberB,
				Fingerprint: containerFingerprint,
				Profile:     profileName,
			})).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, instanceB)

			ginkgo.By("Confirming instance-a and instance-b are reachable before any load balancer exists")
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

			ginkgo.By("Creating a load balancer with a single backend targeting instance-a")
			listenAddr, err = getListenAddress(conn, network)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ipv4A, err := lxd.GetInstanceIPv4(conn, instanceA)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			gomega.Expect(lxd.CreateNetworkLoadBalancer(conn, network, listenAddr,
				[]api.NetworkLoadBalancerBackend{
					{Name: "a", TargetAddress: ipv4A, TargetPort: "22"},
				},
				[]api.NetworkLoadBalancerPort{
					{Protocol: "tcp", ListenPort: "22", TargetBackend: []string{"a"}},
				},
			)).To(gomega.Succeed())
			ginkgo.DeferCleanup(lxd.DeleteNetworkLoadBalancer, conn, network, listenAddr)
		})

		ginkgo.When("a single backend is configured", func() {
			ginkgo.It("the listen address reaches that backend", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceB, listenAddr)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			})
		})

		ginkgo.When("a second backend is added (scaling out)", func() {
			ginkgo.It("the listen address is still reachable with both backends configured", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ipv4B, err := lxd.GetInstanceIPv4(conn, instanceB)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Adding backend b (instance-b) and referencing both backends from the port")
				gomega.Expect(lxd.UpdateNetworkLoadBalancer(conn, network, listenAddr, func(put *api.NetworkLoadBalancerPut) {
					put.Backends = append(put.Backends, api.NetworkLoadBalancerBackend{
						Name: "b", TargetAddress: ipv4B, TargetPort: "22",
					})
					put.Ports[0].TargetBackend = []string{"a", "b"}
				})).To(gomega.Succeed())

				// Either backend may answer here (OVN's own hashing picks which), so this only
				// confirms the listen address still works, not specifically that "b" is live; the
				// next step (removing "a") is what actually proves "b" works.
				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceA, listenAddr)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			})
		})

		ginkgo.When("the first backend is removed (scaling in)", func() {
			ginkgo.It("the listen address is still reachable via the remaining backend alone", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ipv4B, err := lxd.GetInstanceIPv4(conn, instanceB)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Removing backend a, leaving only backend b")
				gomega.Expect(lxd.UpdateNetworkLoadBalancer(conn, network, listenAddr, func(put *api.NetworkLoadBalancerPut) {
					put.Backends = []api.NetworkLoadBalancerBackend{
						{Name: "b", TargetAddress: ipv4B, TargetPort: "22"},
					}

					put.Ports[0].TargetBackend = []string{"b"}
				})).To(gomega.Succeed())

				ginkgo.By("Confirming the listen address is still reachable (now deterministically via instance-b)")
				gomega.Eventually(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceA, listenAddr)
					gm.Expect(err).NotTo(gomega.HaveOccurred())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			})
		})

		ginkgo.When("the port mapping is removed", func() {
			ginkgo.It("the listen address stops working even though a backend is still configured", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Removing the port, leaving backend b defined but unreferenced")
				gomega.Expect(lxd.UpdateNetworkLoadBalancer(conn, network, listenAddr, func(put *api.NetworkLoadBalancerPut) {
					put.Ports = nil
				})).To(gomega.Succeed())

				ginkgo.By("Confirming the listen address no longer works")
				gomega.Consistently(func(gm gomega.Gomega) {
					_, err := lxd.ProbeAddressReachability(conn, instanceA, listenAddr)
					gm.Expect(err).To(gomega.HaveOccurred())
				}).WithTimeout(lbUnreachableTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			})
		})

		ginkgo.When("the load balancer is deleted", func() {
			ginkgo.It("it is gone from the load balancer list", func() {
				conn, err := framework.GetRemoteConnection()
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				ginkgo.By("Deleting the load balancer")
				gomega.Expect(lxd.DeleteNetworkLoadBalancer(conn, network, listenAddr)).To(gomega.Succeed())

				ginkgo.By("Confirming it no longer appears in the network's load balancer list")
				addresses, err := lxd.GetNetworkLoadBalancerAddresses(conn, network)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(addresses).NotTo(gomega.ContainElement(listenAddr))
			})
		})
	},
	ginkgo.Entry("internal", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, "internal", getInternalLoadBalancerListenAddress),
	ginkgo.Entry("external", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, "external", getExternalLoadBalancerListenAddress),
)
