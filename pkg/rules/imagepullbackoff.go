// SPDX-License-Identifier: MIT

package rules

import (
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
)

// CheckImagePullBackOff detects when a container is stuck waiting because its
// image cannot be pulled (ImagePullBackOff or ErrImagePull).
//
// The finding is triggered only by a container's waiting reason. Events are
// used as supporting evidence and only when they are about pulling an image,
// because generic "BackOff"/"Failed" events also appear for crash loops.
func CheckImagePullBackOff(facts *collect.PodFacts) *Finding {
	if facts.Pod == nil {
		return nil
	}
	src := podSource(facts.Pod)

	var evidence []Evidence
	collectPullErrors := func(init bool, statuses []corev1.ContainerStatus) {
		for _, cs := range statuses {
			if cs.State.Waiting == nil || !isImagePullReason(cs.State.Waiting.Reason) {
				continue
			}
			f := statusField(init, cs.Name)
			evidence = append(evidence,
				Evidence{Source: src, Field: f + ".state.waiting.reason", Value: cs.State.Waiting.Reason},
				Evidence{Source: src, Field: f + ".image", Value: cs.Image},
			)
			if cs.State.Waiting.Message != "" {
				evidence = append(evidence,
					Evidence{Source: src, Field: f + ".state.waiting.message", Value: cs.State.Waiting.Message})
			}
		}
	}
	collectPullErrors(false, facts.Pod.Status.ContainerStatuses)
	collectPullErrors(true, facts.Pod.Status.InitContainerStatuses)

	// No container is in a pull-error state: this rule does not apply,
	// regardless of what events say.
	if len(evidence) == 0 {
		return nil
	}

	// Corroborate with pull-related events only. Their messages, together
	// with the waiting messages, say why the pull failed.
	var messages []string
	for _, e := range evidence {
		if strings.HasSuffix(e.Field, ".state.waiting.message") {
			messages = append(messages, e.Value)
		}
	}
	for _, evt := range facts.Events {
		if isImagePullEvent(evt) {
			evidence = append(evidence, eventEvidence(evt))
			messages = append(messages, evt.Message)
		}
	}

	return &Finding{
		Category: CategoryImagePullBackOff,
		Detail:   "One or more containers cannot pull their image. " + pullFailureReason(messages),
		Evidence: evidence,
		Severity: "critical",
	}
}

// pullFailureReason explains why an image pull failed, from the kubelet's
// messages. The most specific causes are checked first: a TLS error message
// also says "failed to resolve reference", for example.
func pullFailureReason(messages []string) string {
	all := strings.ToLower(strings.Join(messages, "\n"))
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(all, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("x509", "certificate signed by unknown authority", "tls: failed to verify certificate"):
		return "The node doesn't trust the registry's TLS certificate (a self-signed or private CA, or a TLS-intercepting proxy " +
			"on the node's network). Add the CA to the node's container runtime trust store, or pull through a registry the nodes trust."
	case has("toomanyrequests", "rate limit"):
		return "The registry is rate-limiting pulls (Docker Hub limits anonymous pulls). Authenticate with an imagePullSecret, " +
			"use a mirror, or retry later."
	case has("no such host", "i/o timeout", "connection refused", "network is unreachable", "dial tcp"):
		return "The node can't reach the registry (DNS or network). Check the registry host name, and the nodes' DNS, proxy and firewall settings."
	case has("repository does not exist or may require authorization"):
		return "The repository doesn't exist, or it is private and needs credentials. Check the image name; for a private " +
			"repository, add an imagePullSecret."
	case has("unauthorized", "authentication required", "access denied", "denied:", "403 forbidden"):
		return "The registry refused the pull: it needs credentials, or these credentials lack access. Add or fix the " +
			"imagePullSecret (on the pod or its service account)."
	case has("manifest unknown", "not found", "no matching manifest"):
		if has("no matching manifest") {
			return "The image exists but not for this node's CPU architecture (e.g. an amd64-only image on an arm64 node). " +
				"Use a multi-architecture image or a matching tag."
		}
		return "The image or tag doesn't exist in the registry. Check the name and tag (typos, or a tag that was never pushed)."
	default:
		return "Check that the image name and tag exist and that imagePullSecrets are configured correctly."
	}
}

func isImagePullReason(reason string) bool {
	return reason == "ImagePullBackOff" || reason == "ErrImagePull"
}

// isImagePullEvent reports whether an event is about pulling an image, e.g.
// `Failed: Failed to pull image "x"` or `BackOff: Back-off pulling image "x"`,
// as opposed to `BackOff: Back-off restarting failed container`.
func isImagePullEvent(evt corev1.Event) bool {
	if evt.Reason != "Failed" && evt.Reason != "BackOff" {
		return false
	}
	msg := strings.ToLower(evt.Message)
	return strings.Contains(msg, "pull") || strings.Contains(msg, "image")
}
