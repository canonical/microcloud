package lxd

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"time"
)

// uiRequestTimeout bounds how long a single liveness probe against a cluster member's web UI waits
// for a response.
const uiRequestTimeout = 10 * time.Second

// CheckUILive probes memberURL (a cluster member's HTTPS API/UI endpoint, e.g.
// "https://10.0.0.1:8443") and returns an error unless it responds with HTTP 200. The member's TLS
// certificate is not verified, since this check only cares about whether the UI is being served,
// not about certificate trust.
func CheckUILive(memberURL string) error {
	client := &http.Client{
		Timeout: uiRequestTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	resp, err := client.Get(memberURL)
	if err != nil {
		return fmt.Errorf("Cannot reach UI at %q: %w", memberURL, err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("UI at %q returned unexpected status %q", memberURL, resp.Status)
	}

	return nil
}
