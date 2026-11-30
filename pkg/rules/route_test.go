// SPDX-License-Identifier: MIT

package rules_test

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
	"github.com/lakshmipriya-rs/kubectl-why/pkg/rules"
)

func route(to string, ingress ...collect.RouteIngress) *collect.Route {
	return &collect.Route{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop", CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour))},
		Spec:       collect.RouteSpec{Host: "web.apps.example.com", To: collect.RouteTargetReference{Kind: "Service", Name: to}},
		Status:     collect.RouteStatus{Ingress: ingress},
	}
}

func admitted(status, reason, msg string) collect.RouteIngress {
	return collect.RouteIngress{RouterName: "default", Conditions: []collect.RouteIngressCondition{
		{Type: "Admitted", Status: status, Reason: reason, Message: msg},
	}}
}

func routeSvc(ports ...corev1.ServicePort) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web"}, Spec: corev1.ServiceSpec{Ports: ports}}
}

func TestRouteNotAdmitted(t *testing.T) {
	tests := []struct {
		reason, want string
	}{
		{"HostAlreadyClaimed", `Another Route already uses host "web.apps.example.com"`},
		{"ExtendedValidationFailed", "TLS certificate"},
		{"InvalidHost", "invalid or not allowed"},
		{"SomethingNew", "reason and message are in the evidence"},
	}
	for _, tc := range tests {
		t.Run(tc.reason, func(t *testing.T) {
			rf := &collect.RouteFacts{Route: route("web", admitted("False", tc.reason, "route web already exposes web.apps.example.com"))}
			f := rules.CheckRouteNotAdmitted(rf)
			if f == nil {
				t.Fatal("expected finding")
			}
			if f.Category != rules.CategoryRouteNotAdmitted || f.Severity != "critical" {
				t.Errorf("category/severity = %s/%s", f.Category, f.Severity)
			}
			if !strings.Contains(f.Detail, `Router "default" rejected Route "web"`) || !strings.Contains(f.Detail, tc.want) {
				t.Errorf("detail should mention the router and %q:\n%s", tc.want, f.Detail)
			}
			if !evidenceContains(f.Evidence, "Route/web status.ingress[default].conditions[Admitted]: False, "+tc.reason) {
				t.Errorf("missing condition evidence: %v", f.Evidence)
			}
		})
	}
}

func TestRouteNotAdmitted_NoRouterStatus(t *testing.T) {
	old := &collect.RouteFacts{Route: route("web")}
	f := rules.CheckRouteNotAdmitted(old)
	if f == nil || f.Severity != "warning" || !strings.Contains(f.Detail, "No router has picked up") {
		t.Fatalf("an hour-old Route with no router status should be flagged, got %+v", f)
	}

	fresh := &collect.RouteFacts{Route: route("web")}
	fresh.Route.CreationTimestamp = metav1.NewTime(time.Now().Add(-10 * time.Second))
	if f := rules.CheckRouteNotAdmitted(fresh); f != nil {
		t.Errorf("a brand-new Route may not have router status yet; got %+v", f)
	}

	if f := rules.CheckRouteNotAdmitted(&collect.RouteFacts{Route: route("web", admitted("True", "", ""))}); f != nil {
		t.Errorf("admitted Route should not be flagged, got %+v", f)
	}
}

func TestRouteBackendMissing(t *testing.T) {
	r := route("web", admitted("True", "", ""))
	r.Spec.AlternateBackends = []collect.RouteTargetReference{{Kind: "Service", Name: "web-canary"}}
	rf := &collect.RouteFacts{Route: r, Services: map[string]*corev1.Service{"web": nil, "web-canary": routeSvc()}}
	f := rules.CheckRouteBackendMissing(rf)
	if f == nil {
		t.Fatal("expected finding")
	}
	for _, want := range []string{"Route/web spec.to.name: web", "Service/web exists: false"} {
		if !evidenceContains(f.Evidence, want) {
			t.Errorf("missing evidence %q in %v", want, f.Evidence)
		}
	}
	if evidenceContains(f.Evidence, "web-canary") {
		t.Errorf("existing alternate backend listed as missing: %v", f.Evidence)
	}
	if !strings.Contains(f.Detail, `Service "web", which doesn't exist in namespace "shop"`) {
		t.Errorf("unexpected detail: %q", f.Detail)
	}

	// Missing alternate backend is reported with its own field.
	rf.Services = map[string]*corev1.Service{"web": routeSvc(), "web-canary": nil}
	if f := rules.CheckRouteBackendMissing(rf); f == nil || !evidenceContains(f.Evidence, "spec.alternateBackends[0].name: web-canary") {
		t.Errorf("missing alternate backend not reported: %+v", f)
	}
}

func TestRoutePortMismatch(t *testing.T) {
	http := corev1.ServicePort{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8080)}
	named := corev1.ServicePort{Name: "web", Port: 80, TargetPort: intstr.FromString("http")}
	unsetTarget := corev1.ServicePort{Name: "plain", Port: 9000}

	tests := []struct {
		name     string
		target   intstr.IntOrString
		ports    []corev1.ServicePort
		wantHint string // empty: no finding
	}{
		{"name matches", intstr.FromString("http"), []corev1.ServicePort{http}, ""},
		{"number matches targetPort", intstr.FromInt32(8080), []corev1.ServicePort{http}, ""},
		{"number matches port when targetPort unset", intstr.FromInt32(9000), []corev1.ServicePort{unsetTarget}, ""},
		{"named service targetPort can't be checked", intstr.FromInt32(1234), []corev1.ServicePort{named}, ""},
		{"wrong name", intstr.FromString("https"), []corev1.ServicePort{http},
			`sends traffic to port name https, which Service "web" doesn't have (its ports, as port→targetPort: 80→8080 (http))`},
		{"service port instead of target port", intstr.FromInt32(80), []corev1.ServicePort{http},
			"port number 80"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := route("web", admitted("True", "", ""))
			r.Spec.Port = &collect.RoutePort{TargetPort: tc.target}
			f := rules.CheckRoutePortMismatch(&collect.RouteFacts{Route: r, Services: map[string]*corev1.Service{"web": routeSvc(tc.ports...)}})
			if tc.wantHint == "" {
				if f != nil {
					t.Errorf("expected no finding, got %+v", f)
				}
				return
			}
			if f == nil || !strings.Contains(f.Detail, tc.wantHint) {
				t.Fatalf("detail should contain %q, got %+v", tc.wantHint, f)
			}
		})
	}

	// A named Service targetPort is resolved through the backend pods.
	withPods := func(target intstr.IntOrString) *rules.Finding {
		r := route("web", admitted("True", "", ""))
		r.Spec.Port = &collect.RoutePort{TargetPort: target}
		pod := corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}},
		}}}}
		return rules.CheckRoutePortMismatch(&collect.RouteFacts{
			Route:       r,
			Services:    map[string]*corev1.Service{"web": routeSvc(named)},
			BackendPods: []corev1.Pod{pod},
		})
	}
	if f := withPods(intstr.FromInt32(8080)); f != nil {
		t.Errorf("8080 is the pods' http port: expected no finding, got %+v", f)
	}
	if f := withPods(intstr.FromInt32(8443)); f == nil || !strings.Contains(f.Detail, "80→http=8080 (web)") ||
		!strings.Contains(f.Detail, "targetPort to web or 8080") {
		t.Errorf("8443 matches nothing: expected a finding showing http=8080, got %+v", f)
	}

	// No spec.port, or a missing Service: nothing to compare.
	if f := rules.CheckRoutePortMismatch(&collect.RouteFacts{Route: route("web"), Services: map[string]*corev1.Service{"web": routeSvc(http)}}); f != nil {
		t.Errorf("no spec.port: expected nil, got %+v", f)
	}
}
