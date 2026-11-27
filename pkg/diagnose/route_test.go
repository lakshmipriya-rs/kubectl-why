// SPDX-License-Identifier: MIT

package diagnose_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
	"github.com/lakshmipriya-rs/kubectl-why/pkg/diagnose"
	"github.com/lakshmipriya-rs/kubectl-why/pkg/target"
)

// routeObj builds a Route the way the API server returns it.
func routeObj(name, toService string, targetPort any, admitted bool) *unstructured.Unstructured {
	spec := map[string]any{
		"host": name + ".apps.example.com",
		"to":   map[string]any{"kind": "Service", "name": toService, "weight": int64(100)},
	}
	if targetPort != nil {
		spec["port"] = map[string]any{"targetPort": targetPort}
	}
	status := "True"
	if !admitted {
		status = "False"
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "route.openshift.io/v1",
		"kind":       "Route",
		"metadata":   map[string]any{"name": name, "namespace": "shop", "creationTimestamp": "2026-01-01T00:00:00Z"},
		"spec":       spec,
		"status": map[string]any{"ingress": []any{map[string]any{
			"host": name + ".apps.example.com", "routerName": "default",
			"conditions": []any{map[string]any{"type": "Admitted", "status": status, "reason": "HostAlreadyClaimed", "message": "host claimed"}},
		}}},
	}}
}

func webService() *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop"},
		Spec: corev1.ServiceSpec{
			Selector: labels,
			Ports:    []corev1.ServicePort{{Name: "http", Port: 80}},
		},
	}
}

// openShiftClients returns clients for a cluster that serves Routes.
func openShiftClients(routes []runtime.Object, objs ...runtime.Object) collect.Clients {
	kube := fake.NewSimpleClientset(objs...)
	kube.Resources = []*metav1.APIResourceList{{
		GroupVersion: "route.openshift.io/v1",
		APIResources: []metav1.APIResource{{Name: "routes", Namespaced: true, Kind: "Route"}},
	}}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{collect.RouteGVR: "RouteList"}, routes...)
	return collect.Clients{Kube: kube, Dynamic: dyn}
}

func categoriesOf(res *diagnose.Result) string {
	return strings.Join(categories(res.Findings), ",")
}

// Route → Service → pod in one result, with one evidence numbering.
func TestRoute_FullChain(t *testing.T) {
	c := openShiftClients([]runtime.Object{routeObj("web", "web", "https", false)}, webService(), crashingPod("web-1"))
	res, err := diagnose.Run(context.Background(), c, "shop", "route/web")
	if err != nil {
		t.Fatal(err)
	}
	if got := categoriesOf(res); got != "RouteNotAdmitted,RoutePortMismatch,NoReadyEndpoints,MissingSecret" {
		t.Errorf("categories = %s", got)
	}
	if res.Target.Kind != target.KindRoute || res.Target.Name != "web" || res.Target.Pod != "web-1" || !res.Target.PodUnhealthy {
		t.Errorf("unexpected target %+v", res.Target)
	}
	if res.Facts == nil || res.Facts.Pod.Name != "web-1" {
		t.Error("pod facts from the Service's pod should be attached")
	}
	n := 0
	for _, f := range res.Findings {
		for _, e := range f.Evidence {
			n++
			if e.ID != "E"+strconv.Itoa(n) {
				t.Fatalf("evidence #%d has ID %s", n, e.ID)
			}
		}
	}
}

func TestRoute_BackendMissing(t *testing.T) {
	c := openShiftClients([]runtime.Object{routeObj("web", "ghost", nil, true)})
	res, err := diagnose.Run(context.Background(), c, "shop", "routes/web")
	if err != nil {
		t.Fatal(err)
	}
	if got := categoriesOf(res); got != "RouteBackendMissing" {
		t.Errorf("categories = %s, want RouteBackendMissing", got)
	}
	if res.Target.Pod != "" {
		t.Errorf("no Service, so no pod; got %q", res.Target.Pod)
	}
}

func TestRoute_Healthy(t *testing.T) {
	healthy := crashingPod("web-1")
	healthy.Status = corev1.PodStatus{
		Phase:      corev1.PodRunning,
		Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: true,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
	}
	c := openShiftClients([]runtime.Object{routeObj("web", "web", "http", true)}, webService(), healthy)
	res, err := diagnose.Run(context.Background(), c, "shop", "route/web")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 0 || res.Target.PodUnhealthy {
		t.Errorf("expected a healthy result, got %s / %+v", categoriesOf(res), res.Target)
	}
}

func TestRoute_NotOpenShift(t *testing.T) {
	// No dynamic client at all.
	_, err := diagnose.Run(context.Background(), collect.Clients{Kube: fake.NewSimpleClientset()}, "shop", "route/web")
	if !errors.Is(err, collect.ErrNoRouteAPI) {
		t.Errorf("no dynamic client: err = %v, want ErrNoRouteAPI", err)
	}

	// A dynamic client, but the cluster's discovery has no route.openshift.io.
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{collect.RouteGVR: "RouteList"})
	_, err = diagnose.Run(context.Background(), collect.Clients{Kube: fake.NewSimpleClientset(), Dynamic: dyn}, "shop", "route/web")
	if !errors.Is(err, collect.ErrNoRouteAPI) {
		t.Errorf("plain Kubernetes: err = %v, want ErrNoRouteAPI", err)
	}

	// OpenShift, but the Route doesn't exist: a normal not-found error.
	_, err = diagnose.Run(context.Background(), openShiftClients(nil), "shop", "route/ghost")
	if err == nil || errors.Is(err, collect.ErrNoRouteAPI) || !strings.Contains(err.Error(), "ghost") {
		t.Errorf("missing Route on OpenShift: err = %v, want a not-found error naming it", err)
	}
}
