// SPDX-License-Identifier: MIT

package collect_test

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
)

func TestParseImageStreamRef(t *testing.T) {
	tests := []struct {
		image           string
		ns, stream, tag string
		internal, ok    bool
	}{
		{"image-registry.openshift-image-registry.svc:5000/shop/myapp:v2", "shop", "myapp", "v2", true, true},
		{"image-registry.openshift-image-registry.svc:5000/builds/myapp@sha256:abc", "builds", "myapp", "", true, true},
		{"image-registry.openshift-image-registry.svc:5000/shop/myapp", "shop", "myapp", "", true, true},
		{"myapp:v2", "pod-ns", "myapp", "v2", false, true},
		{"myapp", "pod-ns", "myapp", "latest", false, true},
		{"docker.io/library/nginx:1.27", "", "", "", false, false},
		{"quay.io/acme/app:1", "", "", "", false, false},
		{"localhost:5000/app:1", "", "", "", false, false},
		{"acme/app:1", "", "", "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.image, func(t *testing.T) {
			ns, stream, tag, internal, ok := collect.ParseImageStreamRef(tc.image, "pod-ns")
			if ns != tc.ns || stream != tc.stream || tag != tc.tag || internal != tc.internal || ok != tc.ok {
				t.Errorf("got (%q, %q, %q, %v, %v), want (%q, %q, %q, %v, %v)",
					ns, stream, tag, internal, ok, tc.ns, tc.stream, tc.tag, tc.internal, tc.ok)
			}
		})
	}
}

func TestCollectImageStreamRefs(t *testing.T) {
	isObj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "image.openshift.io/v1", "kind": "ImageStream",
		"metadata": map[string]any{"name": "myapp", "namespace": "shop"},
		"spec":     map[string]any{"lookupPolicy": map[string]any{"local": false}},
		"status": map[string]any{"tags": []any{map[string]any{
			"tag": "v1", "items": []any{map[string]any{"image": "sha256:abc"}},
		}}},
	}}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{collect.ImageStreamGVR: "ImageStreamList"}, isObj)
	c := collect.Clients{Kube: fake.NewSimpleClientset(), Dynamic: dyn}

	failing := corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "shop"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: "app", Image: "image-registry.openshift-image-registry.svc:5000/shop/myapp:v2"},
			{Name: "missing", Image: "image-registry.openshift-image-registry.svc:5000/shop/ghost:v1"},
			{Name: "fine", Image: "image-registry.openshift-image-registry.svc:5000/shop/myapp:v1"},
		}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{
			{Name: "app", State: failing},
			{Name: "missing", State: failing},
			{Name: "fine", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
		}},
	}
	refs := collect.CollectImageStreamRefs(context.Background(), c, pod)
	if len(refs) != 2 {
		t.Fatalf("expected refs only for the 2 failing containers, got %+v", refs)
	}
	if refs[0].Container != "app" || refs[0].Found == nil || refs[0].Found.Status.Tags[0].Tag != "v1" || refs[0].Tag != "v2" {
		t.Errorf("unexpected ref for app: %+v", refs[0])
	}
	if refs[1].Container != "missing" || refs[1].Found != nil || refs[1].Forbidden {
		t.Errorf("unexpected ref for missing: %+v", refs[1])
	}

	// No dynamic client, or no failing pulls: nothing collected.
	if refs := collect.CollectImageStreamRefs(context.Background(), collect.Clients{Kube: fake.NewSimpleClientset()}, pod); refs != nil {
		t.Errorf("no dynamic client: expected nil, got %+v", refs)
	}
}
