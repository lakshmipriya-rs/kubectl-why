// SPDX-License-Identifier: MIT

package rules_test

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
	"github.com/lakshmipriya-rs/kubectl-why/pkg/rules"
)

func fakePodWithWaiting(reason string) *collect.PodFacts {
	return &collect.PodFacts{
		Pod: &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "bad-img", Namespace: "default"},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  "app",
						Image: "nginx:doesnotexist999",
						State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{
								Reason:  reason,
								Message: "Back-off pulling image",
							},
						},
					},
				},
			},
		},
	}
}

func TestImagePullBackOff_Detected(t *testing.T) {
	for _, reason := range []string{"ImagePullBackOff", "ErrImagePull"} {
		t.Run(reason, func(t *testing.T) {
			facts := fakePodWithWaiting(reason)
			f := rules.CheckImagePullBackOff(facts)
			if f == nil {
				t.Fatalf("expected finding for reason %q, got nil", reason)
			}
			if f.Category != rules.CategoryImagePullBackOff {
				t.Errorf("category = %q, want %q", f.Category, rules.CategoryImagePullBackOff)
			}
			if f.Severity != "critical" {
				t.Errorf("severity = %q, want critical", f.Severity)
			}
			if len(f.Evidence) == 0 {
				t.Error("expected at least one evidence item")
			}
		})
	}
}

func TestImagePullBackOff_NotDetected(t *testing.T) {
	facts := &collect.PodFacts{
		Pod: &corev1.Pod{
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  "app",
						Image: "nginx:latest",
						State: corev1.ContainerState{
							Running: &corev1.ContainerStateRunning{},
						},
					},
				},
			},
		},
	}
	if f := rules.CheckImagePullBackOff(facts); f != nil {
		t.Errorf("expected nil finding for running container, got %+v", f)
	}
}

func TestImagePullBackOff_NilPod(t *testing.T) {
	if f := rules.CheckImagePullBackOff(&collect.PodFacts{}); f != nil {
		t.Error("expected nil for nil pod")
	}
}

func TestImagePullBackOff_InitContainer(t *testing.T) {
	facts := &collect.PodFacts{
		Pod: &corev1.Pod{
			Status: corev1.PodStatus{
				InitContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  "init",
						Image: "badrepo/init:missing",
						State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"},
						},
					},
				},
			},
		},
	}
	f := rules.CheckImagePullBackOff(facts)
	if f == nil {
		t.Fatal("expected finding for init container pull error")
	}
}

// Regression: a crash-looping pod emits "BackOff" events but its image is fine.
// It must not be reported as ImagePullBackOff.
func TestImagePullBackOff_NotTriggeredByCrashLoopEvents(t *testing.T) {
	facts := &collect.PodFacts{
		Pod: &corev1.Pod{
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:  "app",
						Image: "busybox:1.36",
						State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
						},
					},
				},
			},
		},
		Events: []corev1.Event{
			{Reason: "BackOff", Message: "Back-off restarting failed container app in pod crashy"},
			{Reason: "Failed", Message: "Error: failed to start container"},
		},
	}
	if f := rules.CheckImagePullBackOff(facts); f != nil {
		t.Errorf("expected nil for crash-looping pod, got %+v", f)
	}
}

func TestImagePullBackOff_OnlyPullEventsAsEvidence(t *testing.T) {
	facts := fakePodWithWaiting("ImagePullBackOff")
	facts.Events = []corev1.Event{
		{Reason: "BackOff", Message: `Back-off pulling image "nginx:doesnotexist999"`},
		{Reason: "Failed", Message: `Failed to pull image "nginx:doesnotexist999": not found`},
		{Reason: "BackOff", Message: "Back-off restarting failed container sidecar"},
	}
	f := rules.CheckImagePullBackOff(facts)
	if f == nil {
		t.Fatal("expected finding")
	}
	if !evidenceContains(f.Evidence, "Failed to pull image") {
		t.Errorf("expected pull event in evidence, got %v", f.Evidence)
	}
	if evidenceContains(f.Evidence, "restarting failed container") {
		t.Errorf("crash-loop event leaked into evidence: %v", f.Evidence)
	}
}

// The detail says why the pull failed, from the kubelet's messages.
func TestImagePullBackOff_Reasons(t *testing.T) {
	tests := []struct {
		name, event, want string
	}{
		{"tag not found", `Failed to pull image "nginx:doesnotexist999": rpc error: code = NotFound desc = failed to pull and unpack image "docker.io/library/nginx:doesnotexist999": failed to resolve reference "docker.io/library/nginx:doesnotexist999": docker.io/library/nginx:doesnotexist999: not found`,
			"image or tag doesn't exist"},
		{"TLS proxy", `Failed to pull image "busybox:1.36": failed to resolve reference "docker.io/library/busybox:1.36": failed to do request: Head "https://registry-1.docker.io/v2/library/busybox/manifests/1.36": tls: failed to verify certificate: x509: certificate signed by unknown authority`,
			"doesn't trust the registry's TLS certificate"},
		{"private or missing repo", `Failed to pull image "acme/secret-app:1": pull access denied, repository does not exist or may require authorization: server message: insufficient_scope: authorization failed`,
			"doesn't exist, or it is private"},
		{"unauthorized", `Failed to pull image "quay.io/acme/app:1": unexpected status code 401 Unauthorized`,
			"needs credentials"},
		{"DNS", `Failed to pull image "registry.internal/app:1": dial tcp: lookup registry.internal on 10.96.0.10:53: no such host`,
			"can't reach the registry"},
		{"rate limit", `Failed to pull image "redis:7": toomanyrequests: You have reached your unauthenticated pull rate limit`,
			"rate-limiting"},
		{"architecture", `Failed to pull image "acme/tool:1": no matching manifest for linux/arm64/v8 in the manifest list entries`,
			"CPU architecture"},
		{"unknown", `Failed to pull image "x": something unusual`, "Check that the image name and tag exist"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			facts := fakePodWithWaiting("ErrImagePull")
			facts.Events = []corev1.Event{{Reason: "Failed", Message: tc.event}}
			f := rules.CheckImagePullBackOff(facts)
			if f == nil || !strings.Contains(f.Detail, tc.want) {
				t.Fatalf("detail should contain %q, got %+v", tc.want, f)
			}
		})
	}
}
