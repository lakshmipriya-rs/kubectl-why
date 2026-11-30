// SPDX-License-Identifier: MIT

package rules_test

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
	"github.com/lakshmipriya-rs/kubectl-why/pkg/rules"
)

const sccMessage = `pods "web-6d4c9f8b7-" is forbidden: unable to validate against any security context constraint: ` +
	`[provider "anyuid": Forbidden: not usable by user or serviceaccount, ` +
	`provider restricted-v2: spec.containers[0].securityContext.runAsUser: Invalid value: 0: must be in the ranges: [1000650000, 1000659999], ` +
	`spec.containers[0].securityContext.privileged: Invalid value: true: Privileged containers are not allowed, ` +
	`provider "privileged": Forbidden: not usable by user or serviceaccount]`

// An SCC rejection becomes one evidence item per rejected setting, and the
// detail says how to fix each.
func TestReplicaFailure_SCCViolations(t *testing.T) {
	d := deploy(2, "1")
	df := &collect.DeploymentFacts{
		Deployment:  d,
		ReplicaSets: []appsv1.ReplicaSet{replicaSet("web-1", "u1", "1")},
		ReplicaSetEvents: map[string][]corev1.Event{"web-1": {{
			Reason: "FailedCreate", Message: "Error creating: " + sccMessage, Count: 12,
		}}},
	}
	f := rules.CheckReplicaFailure(df)
	if f == nil {
		t.Fatal("expected finding")
	}
	for _, want := range []string{
		"Deployment/web scc rejected spec.containers[0].securityContext.runAsUser: 0 (must be in the ranges: [1000650000, 1000659999])",
		"Deployment/web scc rejected spec.containers[0].securityContext.privileged: true (Privileged containers are not allowed)",
	} {
		if !evidenceContains(f.Evidence, want) {
			t.Errorf("missing evidence %q in %v", want, f.Evidence)
		}
	}
	for _, want := range []string{
		"(0 of 2 exist)",
		"may use (restricted-v2)",
		"remove runAsUser and let OpenShift assign a user ID",
		"remove privileged: true",
	} {
		if !strings.Contains(f.Detail, want) {
			t.Errorf("detail should contain %q:\n%s", want, f.Detail)
		}
	}
}

// permissionPod is a crash-looping container whose last run logged nginx's
// classic error when started as a non-root user.
func permissionPod(annotations map[string]string, sc *corev1.SecurityContext, log string) *collect.PodFacts {
	facts := crashingPod(1, "Error", "starting nginx\n"+log+"\n")
	facts.Pod.Annotations = annotations
	facts.Pod.Spec.Containers = []corev1.Container{{Name: "app", SecurityContext: sc}}
	return facts
}

const nginxPermLog = `nginx: [emerg] mkdir() "/var/cache/nginx/client_temp" failed (13: Permission denied)`

func int64Ptr(n int64) *int64 { return &n }
func boolPtr(b bool) *bool    { return &b }

func TestCrashLoop_PermissionDenied(t *testing.T) {
	tests := []struct {
		name         string
		annotations  map[string]string
		sc           *corev1.SecurityContext
		log          string
		wantDetail   []string
		wantEvidence []string
	}{
		{
			name:        "OpenShift random UID",
			annotations: map[string]string{"openshift.io/scc": "restricted-v2"},
			sc:          &corev1.SecurityContext{RunAsUser: int64Ptr(1000650000)},
			log:         nginxPermLog,
			wantDetail:  []string{`runs under SCC "restricted-v2"`, "random non-root user ID", "chgrp -R 0", "nginxinc/nginx-unprivileged"},
			wantEvidence: []string{
				"Pod/crashy metadata.annotations[openshift.io/scc]: restricted-v2",
				"Pod/crashy spec.containers[app].securityContext.runAsUser (effective): 1000650000",
			},
		},
		{
			name:       "plain Kubernetes, non-root user",
			sc:         &corev1.SecurityContext{RunAsUser: int64Ptr(1001)},
			log:        nginxPermLog,
			wantDetail: []string{"runs as non-root user 1001"},
		},
		{
			name:       "read-only root filesystem",
			sc:         &corev1.SecurityContext{ReadOnlyRootFilesystem: boolPtr(true)},
			log:        "touch: /tmp/ready: Read-only file system",
			wantDetail: []string{"readOnlyRootFilesystem: true", "emptyDir"},
		},
		{
			name:       "no securityContext",
			log:        "open /data/db: permission denied",
			wantDetail: []string{"check file ownership and permissions"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := rules.CheckCrashLoopBackOff(permissionPod(tc.annotations, tc.sc, tc.log))
			if f == nil {
				t.Fatal("expected finding")
			}
			for _, w := range tc.wantDetail {
				if !strings.Contains(f.Detail, w) {
					t.Errorf("detail should contain %q:\n%s", w, f.Detail)
				}
			}
			for _, w := range tc.wantEvidence {
				if !evidenceContains(f.Evidence, w) {
					t.Errorf("missing evidence %q in %v", w, f.Evidence)
				}
			}
		})
	}
}

// The pod-level securityContext applies when the container doesn't set one.
func TestCrashLoop_PermissionDeniedPodLevelUser(t *testing.T) {
	facts := permissionPod(nil, nil, nginxPermLog)
	facts.Pod.Spec.SecurityContext = &corev1.PodSecurityContext{RunAsUser: int64Ptr(2000)}
	f := rules.CheckCrashLoopBackOff(facts)
	if f == nil || !strings.Contains(f.Detail, "non-root user 2000") {
		t.Fatalf("expected the pod-level user in the detail, got %+v", f)
	}
}

// Crashes without a permission error get no permission hint.
func TestCrashLoop_NoPermissionHintForOtherErrors(t *testing.T) {
	f := rules.CheckCrashLoopBackOff(permissionPod(map[string]string{"openshift.io/scc": "restricted-v2"}, nil,
		"FATAL: config file /etc/app/config.yaml not found"))
	if f == nil {
		t.Fatal("expected finding")
	}
	if strings.Contains(f.Detail, "permission") || evidenceContains(f.Evidence, "openshift.io/scc") {
		t.Errorf("no permission error in the logs, so no permission hint expected:\n%s", f.Detail)
	}
}
