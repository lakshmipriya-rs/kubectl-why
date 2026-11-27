// SPDX-License-Identifier: MIT

package collect

import (
	"context"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ImageStreamGVR identifies OpenShift ImageStreams.
var ImageStreamGVR = schema.GroupVersionResource{Group: "image.openshift.io", Version: "v1", Resource: "imagestreams"}

// InternalRegistryHost is the in-cluster address of OpenShift's integrated registry.
const InternalRegistryHost = "image-registry.openshift-image-registry.svc"

// ImageStream is the subset of an OpenShift image.openshift.io/v1 ImageStream
// that kubectl-why reads.
type ImageStream struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ImageStreamSpec   `json:"spec,omitempty"`
	Status            ImageStreamStatus `json:"status,omitempty"`
}

// ImageStreamSpec is the subset of an ImageStream's spec kubectl-why reads.
type ImageStreamSpec struct {
	LookupPolicy struct {
		Local bool `json:"local"`
	} `json:"lookupPolicy,omitempty"`
	Tags []struct {
		Name string `json:"name"`
		From *struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"from,omitempty"`
	} `json:"tags,omitempty"`
}

// ImageStreamStatus lists the tags that actually point at an image.
type ImageStreamStatus struct {
	DockerImageRepository string              `json:"dockerImageRepository,omitempty"`
	Tags                  []NamedTagEventList `json:"tags,omitempty"`
}

// NamedTagEventList is a tag's history and import conditions.
type NamedTagEventList struct {
	Tag   string `json:"tag"`
	Items []struct {
		DockerImageReference string `json:"dockerImageReference,omitempty"`
		Image                string `json:"image,omitempty"`
	} `json:"items,omitempty"`
	Conditions []struct {
		Type    string `json:"type"`
		Status  string `json:"status"`
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message,omitempty"`
	} `json:"conditions,omitempty"`
}

// ImageRef is a container image that may be served by an ImageStream.
type ImageRef struct {
	Container string // container name ("init:x" for init containers)
	Image     string // as written in the pod spec
	// Internal is true for a reference to OpenShift's integrated registry
	// (…openshift-image-registry.svc:5000/<namespace>/<stream>:<tag>);
	// false for a short name ("myapp:latest") that a local ImageStream could resolve.
	Internal  bool
	Namespace string
	Stream    string
	Tag       string // empty for a digest reference
	// Found is the ImageStream, or nil if it doesn't exist.
	Found *ImageStream
	// Forbidden is true when the ImageStream couldn't be read (no permission).
	Forbidden bool
}

// ParseImageStreamRef says whether image can refer to an ImageStream and
// which one. podNamespace is used for short names.
func ParseImageStreamRef(image, podNamespace string) (ns, stream, tag string, internal, ok bool) {
	name := image
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i] // digest: no tag to check
	} else if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
	}
	parts := strings.Split(name, "/")
	switch {
	case len(parts) == 3 && strings.HasPrefix(parts[0], InternalRegistryHost):
		return parts[1], parts[2], tag, true, true
	case len(parts) == 1 && parts[0] != "":
		// A short name like "myapp": Kubernetes would pull docker.io/library/myapp
		// unless a local ImageStream with lookupPolicy.local resolves it.
		if tag == "" && !strings.Contains(image, "@") {
			tag = "latest"
		}
		return podNamespace, parts[0], tag, false, true
	default:
		return "", "", "", false, false
	}
}

// CollectImageStreamRefs looks up the ImageStream behind every container
// whose image pull is failing. It returns nil when there is no dynamic client
// or no failing pull. On a cluster without ImageStreams, short names simply
// find no stream; only internal-registry references can be "missing".
func CollectImageStreamRefs(ctx context.Context, c Clients, pod *corev1.Pod) []ImageRef {
	if c.Dynamic == nil || pod == nil {
		return nil
	}
	failing := map[string]bool{}
	for _, cs := range pod.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil && (w.Reason == "ErrImagePull" || w.Reason == "ImagePullBackOff") {
			failing[cs.Name] = true
		}
	}
	for _, cs := range pod.Status.InitContainerStatuses {
		if w := cs.State.Waiting; w != nil && (w.Reason == "ErrImagePull" || w.Reason == "ImagePullBackOff") {
			failing[InitLogKey(cs.Name)] = true
		}
	}
	if len(failing) == 0 {
		return nil
	}

	streams := map[string]*ImageRef{} // cache by namespace/stream
	var refs []ImageRef
	add := func(key, image string) {
		if !failing[key] {
			return
		}
		ns, stream, tag, internal, ok := ParseImageStreamRef(image, pod.Namespace)
		if !ok {
			return
		}
		ref := ImageRef{Container: key, Image: image, Internal: internal, Namespace: ns, Stream: stream, Tag: tag}
		if cached, done := streams[ns+"/"+stream]; done {
			ref.Found, ref.Forbidden = cached.Found, cached.Forbidden
		} else {
			u, err := c.Dynamic.Resource(ImageStreamGVR).Namespace(ns).Get(ctx, stream, metav1.GetOptions{})
			switch {
			case err == nil:
				is := &ImageStream{}
				if runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, is) == nil {
					ref.Found = is
				}
			case apierrors.IsForbidden(err):
				ref.Forbidden = true
			}
			streams[ns+"/"+stream] = &ref
		}
		refs = append(refs, ref)
	}
	for _, ctr := range pod.Spec.InitContainers {
		add(InitLogKey(ctr.Name), ctr.Image)
	}
	for _, ctr := range pod.Spec.Containers {
		add(ctr.Name, ctr.Image)
	}
	return refs
}
