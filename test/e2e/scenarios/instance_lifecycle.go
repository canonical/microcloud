package scenarios

import (
	"fmt"
	"time"

	"github.com/canonical/lxd/shared/api"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

// commandExecTimeout is the maximum time to wait for a command to execute inside an instance.
const commandExecTimeout = 1 * time.Minute

var _ = ginkgo.Describe("Instance lifecycle", ginkgo.Label("risk-low", "builtin"), ginkgo.Ordered, func() {
	var (
		conn                                *lxd.Connection
		members                             []string
		containerFingerprint, vmFingerprint string
	)

	ginkgo.BeforeAll(func() {
		p, err := framework.GetProvisioner()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		containerFingerprint, vmFingerprint, err = p.EnsureBaseImages(framework.ProjectName, framework.SkipLaunchVMs())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		conn, err = framework.GetRemoteConnection()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		ginkgo.By("Fetching every cluster member")
		members, err = conn.GetClusterMembers()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(members).NotTo(gomega.BeEmpty())
	})

	runInstanceLifecycle := func(instanceType api.InstanceType) {
		fingerprint := containerFingerprint
		if instanceType == api.InstanceTypeVM {
			fingerprint = vmFingerprint
		}

		for _, member := range members {
			name := lxd.RandomInstanceName("e2e-lifecycle-")

			ginkgo.DeferCleanup(lxd.DeleteInstance, conn, name)

			ginkgo.By(fmt.Sprintf("Creating a %s instance on %s", instanceType, member))
			err := lxd.LaunchInstance(conn, lxd.Spec{
				Name:        name,
				Type:        instanceType,
				Target:      member,
				Fingerprint: fingerprint,
				Profile:     framework.ProfileName,
			})
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			ginkgo.By("Confirming it is running with an IPv4 address")
			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, name)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))

				ipv4, err := lxd.GetInstanceIPv4(conn, name)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(ipv4).NotTo(gomega.BeEmpty())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Confirming a command can be executed inside it")
			gomega.Eventually(func(g gomega.Gomega) {
				_, stderr, exitCode, err := lxd.ExecInInstanceOn(conn.Server(), name, []string{"true"}, nil, commandExecTimeout)
				g.Expect(err).NotTo(gomega.HaveOccurred(), "stderr: %s", stderr)
				g.Expect(exitCode).To(gomega.Equal(0), "stderr: %s", stderr)
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Stopping the instance")
			gomega.Expect(lxd.EnsureInstanceState(conn, name, api.Stopped)).To(gomega.Succeed())
			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, name)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Stopped.String()))
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Starting the instance again")
			gomega.Expect(lxd.EnsureInstanceState(conn, name, api.Running)).To(gomega.Succeed())

			ginkgo.By("Confirming it re-acquires an IPv4 address")
			gomega.Eventually(func(g gomega.Gomega) {
				status, err := lxd.GetInstanceStatus(conn, name)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(status).To(gomega.Equal(api.Running.String()))

				ipv4, err := lxd.GetInstanceIPv4(conn, name)
				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(ipv4).NotTo(gomega.BeEmpty())
			}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())

			ginkgo.By("Deleting the instance")
			gomega.Expect(lxd.DeleteInstance(conn, name)).To(gomega.Succeed())

			names, err := lxd.GetInstanceNames(conn)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(names).NotTo(gomega.ContainElement(name))
		}
	}

	args := []any{
		runInstanceLifecycle,
		ginkgo.Entry("when instances are containers", api.InstanceTypeContainer),
	}

	if !framework.SkipLaunchVMs() {
		args = append(args, ginkgo.Entry("when instances are virtual machines", api.InstanceTypeVM))
	}

	ginkgo.DescribeTable("create, exec, stop, start, and delete instances across every member", args...)
})
