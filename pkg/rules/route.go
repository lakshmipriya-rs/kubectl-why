// SPDX-License-Identifier: MIT

package rules

import (
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
)

// routeAdmissionGrace is how long a new Route may go without any router
// status before that counts as a problem.
const routeAdmissionGrace = 2 * time.Minute

// RouteRuleFunc is the signature of rules that diagnose an OpenShift Route.
type RouteRuleFunc func(rf *collect.RouteFacts) *Finding

var routeRegistry = []RouteRuleFunc{
	CheckRouteNotAdmitted,
	CheckRouteBackendMissing,
	CheckRoutePortMismatch,
}

// now is replaceable in tests.
var now = time.Now

// RunRouteRules runs every Route rule. Callers merging these with other
// findings should call AssignEvidenceIDs again on the combined list.
func RunRouteRules(rf *collect.RouteFacts) []Finding {
	var findings []Finding
	for _, rule := range routeRegistry {
		if f := rule(rf); f != nil {
			findings = append(findings, *f)
		}
	}
	AssignEvidenceIDs(findings)
	return findings
}

// CheckRouteNotAdmitted reports a Route a router rejected (Admitted=False),
// or that no router has picked up at all.
func CheckRouteNotAdmitted(rf *collect.RouteFacts) *Finding {
	if rf == nil || rf.Route == nil {
		return nil
	}
	r := rf.Route
	src := "Route/" + r.Name

	if len(r.Status.Ingress) == 0 {
		if r.CreationTimestamp.IsZero() || now().Sub(r.CreationTimestamp.Time) < routeAdmissionGrace {
			return nil // just created: routers may not have reported yet
		}
		return &Finding{
			Category: CategoryRouteNotAdmitted,
			Detail: fmt.Sprintf("No router has picked up Route %q. Check that a router (IngressController) serves this namespace "+
				"and the Route's labels, if routers are sharded.", r.Name),
			Evidence: []Evidence{{Source: src, Field: "status.ingress", Value: "empty (no router has reported on this Route)"}},
			Severity: "warning",
		}
	}

	var (
		evidence []Evidence
		details  []string
	)
	for _, ing := range r.Status.Ingress {
		for _, c := range ing.Conditions {
			if c.Type != "Admitted" || c.Status != string(corev1.ConditionFalse) {
				continue
			}
			router := ing.RouterName
			if router == "" {
				router = "default"
			}
			evidence = append(evidence, Evidence{
				Source: src,
				Field:  fmt.Sprintf("status.ingress[%s].conditions[Admitted]", router),
				Value:  fmt.Sprintf("False, %s: %s", c.Reason, c.Message),
			})
			details = append(details, routeRejection(r, router, c))
		}
	}
	if len(details) == 0 {
		return nil
	}
	return &Finding{
		Category: CategoryRouteNotAdmitted,
		Detail:   strings.Join(dedupe(details), " "),
		Evidence: evidence,
		Severity: "critical",
	}
}

func routeRejection(r *collect.Route, router string, c collect.RouteIngressCondition) string {
	prefix := fmt.Sprintf("Router %q rejected Route %q, so it serves no traffic for it. ", router, r.Name)
	switch c.Reason {
	case "HostAlreadyClaimed":
		return prefix + fmt.Sprintf("Another Route already uses host %q (the older Route wins). Use a different host, or remove the other Route.", r.Spec.Host)
	case "ExtendedValidationFailed":
		return prefix + "Its configuration failed validation, usually the TLS certificate, key or CA (invalid, expired, mismatched, or not matching the host). The router's message is in the evidence."
	case "InvalidHost":
		return prefix + fmt.Sprintf("Host %q is invalid or not allowed by the router. Use a valid DNS name, or leave spec.host empty to get a generated one.", r.Spec.Host)
	default:
		return prefix + "The router's reason and message are in the evidence."
	}
}

// CheckRouteBackendMissing reports Services a Route points to that don't exist.
func CheckRouteBackendMissing(rf *collect.RouteFacts) *Finding {
	if rf == nil || rf.Route == nil {
		return nil
	}
	r := rf.Route
	src := "Route/" + r.Name

	var (
		evidence []Evidence
		missing  []string
	)
	refs := append([]collect.RouteTargetReference{r.Spec.To}, r.Spec.AlternateBackends...)
	for i, ref := range refs {
		svc, known := rf.Services[ref.Name]
		if !known || svc != nil {
			continue
		}
		field := "spec.to.name"
		if i > 0 {
			field = fmt.Sprintf("spec.alternateBackends[%d].name", i-1)
		}
		evidence = append(evidence,
			Evidence{Source: src, Field: field, Value: ref.Name},
			Evidence{Source: "Service/" + ref.Name, Field: "exists", Value: "false"},
		)
		missing = append(missing, fmt.Sprintf("%q", ref.Name))
	}
	if len(missing) == 0 {
		return nil
	}
	return &Finding{
		Category: CategoryRouteBackendMissing,
		Detail: fmt.Sprintf("Route %q sends traffic to Service %s, which doesn't exist in namespace %q, so requests fail "+
			"(typically with the router's \"Application is not available\" page). Create the Service, or fix the name in the Route.",
			r.Name, strings.Join(missing, ", "), r.Namespace),
		Evidence: evidence,
		Severity: "critical",
	}
}

// CheckRoutePortMismatch reports a Route whose spec.port.targetPort matches
// no port of its Service. A name must match a Service port name; a number
// must match a Service port's targetPort (the pods' port).
func CheckRoutePortMismatch(rf *collect.RouteFacts) *Finding {
	if rf == nil || rf.Route == nil || rf.Route.Spec.Port == nil {
		return nil
	}
	r := rf.Route
	svc := rf.Services[r.Spec.To.Name]
	if svc == nil || len(svc.Spec.Ports) == 0 {
		return nil
	}
	tp := r.Spec.Port.TargetPort

	for _, sp := range svc.Spec.Ports {
		if tp.Type == intstr.String && sp.Name == tp.StrVal {
			return nil
		}
		if tp.Type == intstr.Int {
			target := sp.TargetPort
			switch {
			case target.Type == intstr.String && target.StrVal != "":
				// Named target port: resolve it through the pods' container ports.
				n, ok := namedContainerPort(rf.BackendPods, target.StrVal)
				if !ok {
					return nil // no pods to resolve it with: can't tell
				}
				target = intstr.FromInt32(n)
			case target.IntVal == 0:
				target = intstr.FromInt32(sp.Port)
			}
			if target.IntVal == tp.IntVal {
				return nil
			}
		}
	}

	var ports, valid []string
	for _, sp := range svc.Spec.Ports {
		target := sp.TargetPort.String()
		if sp.TargetPort.IntVal == 0 && sp.TargetPort.StrVal == "" {
			target = fmt.Sprint(sp.Port) // unset targetPort defaults to port
		}
		p := fmt.Sprintf("%d→%s", sp.Port, target)
		if sp.Name != "" {
			valid = append(valid, sp.Name)
		}
		if sp.TargetPort.Type == intstr.String && sp.TargetPort.StrVal != "" {
			if n, ok := namedContainerPort(rf.BackendPods, sp.TargetPort.StrVal); ok {
				p = fmt.Sprintf("%d→%s=%d", sp.Port, sp.TargetPort.StrVal, n)
				valid = append(valid, fmt.Sprint(n))
			}
		} else {
			valid = append(valid, target)
		}
		if sp.Name != "" {
			p += " (" + sp.Name + ")"
		}
		ports = append(ports, p)
	}
	kind := "port number"
	if tp.Type == intstr.String {
		kind = "port name"
	}
	hint := "one of the Service's port names or target port numbers"
	if valid = dedupe(valid); len(valid) > 0 {
		hint = strings.Join(valid, " or ")
	}
	return &Finding{
		Category: CategoryRoutePortMismatch,
		Detail: fmt.Sprintf("Route %q sends traffic to %s %s, which Service %q doesn't have (its ports, as port→targetPort: %s). "+
			"Set the Route's spec.port.targetPort to %s.",
			r.Name, kind, tp.String(), svc.Name, strings.Join(ports, ", "), hint),
		Evidence: []Evidence{
			{Source: "Route/" + r.Name, Field: "spec.port.targetPort", Value: tp.String()},
			{Source: "Service/" + svc.Name, Field: "spec.ports", Value: strings.Join(ports, ", ")},
		},
		Severity: "critical",
	}
}

// namedContainerPort finds the number of the container port called name in
// any of pods.
func namedContainerPort(pods []corev1.Pod, name string) (int32, bool) {
	for _, p := range pods {
		for _, c := range p.Spec.Containers {
			for _, cp := range c.Ports {
				if cp.Name == name {
					return cp.ContainerPort, true
				}
			}
		}
	}
	return 0, false
}
