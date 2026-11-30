// SPDX-License-Identifier: MIT

package collect

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// RouteGVR identifies OpenShift Routes.
var RouteGVR = schema.GroupVersionResource{Group: "route.openshift.io", Version: "v1", Resource: "routes"}

// ErrNoRouteAPI means the cluster doesn't serve OpenShift Routes (it isn't OpenShift).
var ErrNoRouteAPI = errors.New("this cluster doesn't serve OpenShift Routes (route.openshift.io/v1); Routes exist only on OpenShift")

// Route is the subset of an OpenShift route.openshift.io/v1 Route that
// kubectl-why reads. It's decoded from the dynamic client, so no OpenShift
// client library is needed.
type Route struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              RouteSpec   `json:"spec"`
	Status            RouteStatus `json:"status,omitempty"`
}

// RouteSpec is the subset of a Route's spec kubectl-why reads.
type RouteSpec struct {
	Host              string                 `json:"host,omitempty"`
	Path              string                 `json:"path,omitempty"`
	To                RouteTargetReference   `json:"to"`
	AlternateBackends []RouteTargetReference `json:"alternateBackends,omitempty"`
	Port              *RoutePort             `json:"port,omitempty"`
	TLS               *RouteTLS              `json:"tls,omitempty"`
}

// RouteTargetReference points a Route at a Service.
type RouteTargetReference struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Weight *int32 `json:"weight,omitempty"`
}

// RoutePort selects the Service port a Route sends traffic to.
type RoutePort struct {
	TargetPort intstr.IntOrString `json:"targetPort"`
}

// RouteTLS is a Route's TLS configuration.
type RouteTLS struct {
	Termination                   string `json:"termination"`
	InsecureEdgeTerminationPolicy string `json:"insecureEdgeTerminationPolicy,omitempty"`
}

// RouteStatus says which routers admitted the Route.
type RouteStatus struct {
	Ingress []RouteIngress `json:"ingress,omitempty"`
}

// RouteIngress is one router's view of the Route.
type RouteIngress struct {
	Host       string                  `json:"host,omitempty"`
	RouterName string                  `json:"routerName,omitempty"`
	Conditions []RouteIngressCondition `json:"conditions,omitempty"`
}

// RouteIngressCondition is e.g. Admitted=False, reason HostAlreadyClaimed.
type RouteIngressCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// RouteFacts is the raw data collected about a Route and its backends.
type RouteFacts struct {
	Route *Route
	// Services the Route points to (spec.to and alternateBackends), by name.
	// A name mapped to nil means the Service doesn't exist.
	Services map[string]*corev1.Service
	// BackendPods are the pods selected by the spec.to Service, used to
	// resolve named target ports (e.g. "http" → 8080).
	BackendPods []corev1.Pod
}

// CollectRoute fetches a Route and the Services it points to.
func CollectRoute(ctx context.Context, c Clients, name, namespace string) (*RouteFacts, error) {
	if c.Dynamic == nil {
		return nil, ErrNoRouteAPI
	}
	u, err := c.Dynamic.Resource(RouteGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		// A missing Route and a missing Route API both look like NotFound;
		// ask discovery which one it is.
		if apierrors.IsNotFound(err) && c.Kube != nil {
			if _, derr := c.Kube.Discovery().ServerResourcesForGroupVersion(RouteGVR.GroupVersion().String()); derr != nil {
				return nil, ErrNoRouteAPI
			}
		}
		return nil, fmt.Errorf("getting route %s/%s: %w", namespace, name, err)
	}
	route := &Route{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, route); err != nil {
		return nil, fmt.Errorf("decoding route %s/%s: %w", namespace, name, err)
	}

	rf := &RouteFacts{Route: route, Services: map[string]*corev1.Service{}}
	for _, ref := range append([]RouteTargetReference{route.Spec.To}, route.Spec.AlternateBackends...) {
		if ref.Kind != "" && ref.Kind != "Service" {
			continue
		}
		if _, done := rf.Services[ref.Name]; done {
			continue
		}
		svc, err := c.Kube.CoreV1().Services(namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			rf.Services[ref.Name] = nil
		case err != nil:
			return nil, fmt.Errorf("getting service %s/%s: %w", namespace, ref.Name, err)
		default:
			rf.Services[ref.Name] = svc
		}
	}

	if svc := rf.Services[route.Spec.To.Name]; svc != nil && len(svc.Spec.Selector) > 0 {
		sel := labels.SelectorFromSet(svc.Spec.Selector).String()
		pods, err := c.Kube.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
		if err != nil {
			return nil, fmt.Errorf("listing pods of service %s/%s: %w", namespace, svc.Name, err)
		}
		rf.BackendPods = pods.Items
	}
	return rf, nil
}
