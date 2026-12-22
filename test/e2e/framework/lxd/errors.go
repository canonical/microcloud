package lxd

import (
	"strings"

	"github.com/canonical/lxd/shared/api"
)

// isAlreadyExists reports whether err looks like an LXD "already exists" error, so create
// operations can be idempotent.
func isAlreadyExists(err error) bool {
	if err == nil {
		return false
	}

	return api.StatusErrorCheck(err, 409) || strings.Contains(strings.ToLower(err.Error()), "already exists")
}

// isProjectNotFound reports whether err looks like an LXD "project not found" error. Some LXD
// endpoints (e.g. profile deletion) report a missing project as a generic 500 rather than a 404,
// so this string-based check is needed in addition to api.StatusErrorCheck(err, 404) to keep
// delete operations idempotent when the containing project has already been removed.
func isProjectNotFound(err error) bool {
	if err == nil {
		return false
	}

	return strings.Contains(strings.ToLower(err.Error()), "project not found")
}

// isForwardNotFound reports whether err looks like an LXD "network forward not found" error. A
// forward's delete operation reports this in its own failure message rather than as an HTTP
// status once the request has been accepted as an async operation, so this string-based check is
// needed in addition to api.StatusErrorCheck(err, 404) to keep DeleteNetworkForward idempotent.
func isForwardNotFound(err error) bool {
	if err == nil {
		return false
	}

	return api.StatusErrorCheck(err, 404) || strings.Contains(strings.ToLower(err.Error()), "network forward not found")
}

// isLoadBalancerNotFound reports whether err looks like an LXD "network load balancer not found"
// error. A load balancer's delete operation reports this in its own failure message rather than as
// an HTTP status once the request has been accepted as an async operation, so this string-based
// check is needed in addition to api.StatusErrorCheck(err, 404) to keep DeleteNetworkLoadBalancer
// idempotent.
func isLoadBalancerNotFound(err error) bool {
	if err == nil {
		return false
	}

	return api.StatusErrorCheck(err, 404) || strings.Contains(strings.ToLower(err.Error()), "network load balancer not found")
}
