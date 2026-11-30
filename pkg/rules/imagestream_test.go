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

const internalImage = "image-registry.openshift-image-registry.svc:5000/shop/myapp:v2"

// stream builds an ImageStream with images for the given tags.
func stream(ns string, local bool, tags ...string) *collect.ImageStream {
	is := &collect.ImageStream{ObjectMeta: metav1.ObjectMeta{Name: "myapp", Namespace: ns}}
	is.Spec.LookupPolicy.Local = local
	is.Status.DockerImageRepository = "image-registry.openshift-image-registry.svc:5000/" + ns + "/myapp"
	for _, t := range tags {
		tl := collect.NamedTagEventList{Tag: t}
		tl.Items = append(tl.Items, struct {
			DockerImageReference string `json:"dockerImageReference,omitempty"`
			Image                string `json:"image,omitempty"`
		}{Image: "sha256:abc"})
		is.Status.Tags = append(is.Status.Tags, tl)
	}
	return is
}

func isFacts(ref collect.ImageRef) *collect.PodFacts {
	return &collect.PodFacts{
		Pod: &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "app-1", Namespace: "shop"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: ref.Image}}},
		},
		ImageRefs: []collect.ImageRef{ref},
	}
}

func internalRef(ns string, found *collect.ImageStream) collect.ImageRef {
	return collect.ImageRef{Container: "app", Image: internalImage, Internal: true, Namespace: ns, Stream: "myapp", Tag: "v2", Found: found}
}

func TestImageStream(t *testing.T) {
	importFailed := stream("shop", false, "v1")
	importFailed.Status.Tags = append(importFailed.Status.Tags, collect.NamedTagEventList{Tag: "v2"})
	importFailed.Status.Tags[1].Conditions = append(importFailed.Status.Tags[1].Conditions, struct {
		Type    string `json:"type"`
		Status  string `json:"status"`
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message,omitempty"`
	}{Type: "ImportSuccess", Status: "False", Reason: "NotFound", Message: "docker.io/acme/myapp:v2: not found"})

	tests := []struct {
		name       string
		ref        collect.ImageRef
		wantDetail []string
		wantEv     []string
	}{
		{"stream missing", internalRef("shop", nil),
			[]string{`ImageStream "myapp" in project "shop", which doesn't exist`, "oc import-image"},
			[]string{"Pod/app-1 spec.containers[app].image: " + internalImage, "ImageStream/myapp exists: false"}},
		{"tag missing", internalRef("shop", stream("shop", false, "v1", "latest")),
			[]string{`tag "v2" of ImageStream "myapp", which has no such tag (existing tags: v1, latest)`},
			[]string{"ImageStream/myapp status.tags: v1, latest"}},
		{"import failed", internalRef("shop", importFailed),
			[]string{"importing that tag failed: docker.io/acme/myapp:v2: not found", "oc import-image myapp:v2"},
			[]string{"ImageStream/myapp status.tags[v2].conditions[ImportSuccess]: False, NotFound"}},
		{"other project", internalRef("builds", stream("builds", false, "v2")),
			[]string{`in project "builds", but the pod runs in project "shop"`, "system:image-puller system:serviceaccount:shop:default -n builds"},
			[]string{"ImageStream/builds/myapp namespace: builds (pod is in shop)"}},
		{"other project, unreadable", func() collect.ImageRef { r := internalRef("builds", nil); r.Forbidden = true; return r }(),
			[]string{"may not read either", "system:image-puller"},
			[]string{"ImageStream/builds/myapp readable: false (forbidden)"}},
		{"short name, lookup off",
			collect.ImageRef{Container: "app", Image: "myapp:v2", Namespace: "shop", Stream: "myapp", Tag: "v2", Found: stream("shop", false, "v2")},
			[]string{"local lookup is off", "docker.io/library/myapp", "oc set image-lookup myapp",
				"image-registry.openshift-image-registry.svc:5000/shop/myapp:<tag>"},
			[]string{"ImageStream/myapp spec.lookupPolicy.local: false"}},
		{"short name, lookup on, tag missing",
			collect.ImageRef{Container: "app", Image: "myapp:v2", Namespace: "shop", Stream: "myapp", Tag: "v2", Found: stream("shop", true, "v1")},
			[]string{`has no such tag (existing tags: v1)`}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := rules.CheckImageStream(isFacts(tc.ref))
			if f == nil {
				t.Fatal("expected finding")
			}
			if f.Category != rules.CategoryImageStream {
				t.Errorf("category = %s", f.Category)
			}
			for _, w := range tc.wantDetail {
				if !strings.Contains(f.Detail, w) {
					t.Errorf("detail should contain %q:\n%s", w, f.Detail)
				}
			}
			for _, w := range tc.wantEv {
				if !evidenceContains(f.Evidence, w) {
					t.Errorf("missing evidence %q in %v", w, f.Evidence)
				}
			}
		})
	}
}

func TestImageStream_NotTriggered(t *testing.T) {
	for name, ref := range map[string]collect.ImageRef{
		// Plain Kubernetes / no such stream: a short name is just a normal image.
		"short name, no stream": {Container: "app", Image: "nginx:1.27", Namespace: "shop", Stream: "nginx", Tag: "1.27"},
		// Everything exists in the same project: the pull fails for another reason.
		"internal, all good": internalRef("shop", stream("shop", false, "v2")),
		// Short name resolved locally and the tag exists.
		"short name, lookup on": {Container: "app", Image: "myapp:v2", Namespace: "shop", Stream: "myapp", Tag: "v2", Found: stream("shop", true, "v2")},
	} {
		t.Run(name, func(t *testing.T) {
			if f := rules.CheckImageStream(isFacts(ref)); f != nil {
				t.Errorf("expected nil, got %+v", f)
			}
		})
	}
	if rules.CheckImageStream(&collect.PodFacts{}) != nil {
		t.Error("nil pod: expected nil")
	}
}
