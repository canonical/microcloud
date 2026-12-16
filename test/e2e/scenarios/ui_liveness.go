package scenarios

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/canonical/microcloud/microcloud/test/e2e/framework"
	"github.com/canonical/microcloud/microcloud/test/e2e/framework/lxd"
)

var _ = ginkgo.Describe("UI Liveness", ginkgo.Label("risk-low", "builtin"), func() {
	ginkgo.When("querying the web UI on every cluster member", func() {
		ginkgo.It("responds with 200 OK", func() {
			conn, err := framework.GetRemoteConnection()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())

			urls, err := conn.GetClusterMemberURLs()
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(urls).NotTo(gomega.BeEmpty())

			for _, url := range urls {
				ginkgo.By("Probing endpoint " + url)

				gomega.Eventually(func(g gomega.Gomega) {
					g.Expect(lxd.CheckUILive(url)).To(gomega.Succeed())
				}).WithTimeout(lxd.DefaultEventuallyTimeout).WithPolling(lxd.DefaultRetryInterval).Should(gomega.Succeed())
			}
		})
	})
})
