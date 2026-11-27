// SPDX-License-Identifier: MIT

package rules

import (
	"fmt"
	"regexp"
	"strings"
)

// sccAnnotation is set by OpenShift on every admitted pod: the name of the
// Security Context Constraint the pod was admitted under.
const sccAnnotation = "openshift.io/scc"

// sccViolation is one setting an SCC rejected.
type sccViolation struct {
	Field  string // e.g. spec.containers[0].securityContext.runAsUser
	Value  string // e.g. 0
	Reason string // e.g. must be in the ranges: [1000650000, 1000659999]
}

// sccRejection is a parsed "unable to validate against any security context
// constraint" message.
type sccRejection struct {
	// Usable lists the SCCs the pod's service account may use (and that
	// rejected the pod). The rest are "not usable by user or serviceaccount".
	Usable     []string
	Violations []sccViolation
}

var (
	// Splits the bracketed list into one chunk per provider.
	sccProviderRe = regexp.MustCompile(`provider "?([A-Za-z0-9.-]+)"?: `)
	// One "<field>: Invalid value: <value>: <reason>" violation. Field paths
	// start with spec. (sometimes .spec.); the reason runs to the next
	// violation, provider or the end of the list.
	sccViolationRe = regexp.MustCompile(`\.?(spec\.[A-Za-z0-9_.\[\]]+): Invalid value: (.+?): (.+?)(?:, (?:\.?spec\.|provider )|$)`)
)

// parseSCCRejection extracts the usable SCCs and their violations from an
// OpenShift SCC admission error. ok is false if msg isn't one.
func parseSCCRejection(msg string) (rej sccRejection, ok bool) {
	i := strings.Index(msg, "unable to validate against any security context constraint")
	if i < 0 {
		return rej, false
	}
	body := msg[i:]

	locs := sccProviderRe.FindAllStringSubmatchIndex(body, -1)
	seen := map[sccViolation]bool{}
	for n, loc := range locs {
		name := body[loc[2]:loc[3]]
		end := len(body)
		if n+1 < len(locs) {
			end = locs[n+1][0]
		}
		// Drop the ", " separator before the next provider, or the list's
		// closing "]" after the last one, but not a "]" inside a reason
		// (e.g. "must be in the ranges: [1000650000, 1000659999]").
		chunk := strings.TrimSuffix(strings.TrimSpace(body[loc[1]:end]), ",")
		if n == len(locs)-1 {
			chunk = strings.TrimSuffix(chunk, "]")
		}
		if strings.HasPrefix(chunk, "Forbidden: not usable by user or serviceaccount") {
			continue
		}
		rej.Usable = append(rej.Usable, name)
		for _, v := range parseSCCViolations(chunk) {
			if !seen[v] {
				seen[v] = true
				rej.Violations = append(rej.Violations, v)
			}
		}
	}
	return rej, true
}

// parseSCCViolations splits one provider's chunk into violations.
func parseSCCViolations(chunk string) []sccViolation {
	var out []sccViolation
	rest := chunk
	for {
		m := sccViolationRe.FindStringSubmatchIndex(rest)
		if m == nil {
			return out
		}
		out = append(out, sccViolation{
			Field:  rest[m[2]:m[3]],
			Value:  strings.TrimSpace(rest[m[4]:m[5]]),
			Reason: strings.TrimSpace(rest[m[6]:m[7]]),
		})
		// Continue right after this violation's reason.
		rest = rest[m[7]:]
		rest = strings.TrimPrefix(strings.TrimLeft(rest, ", "), ".")
	}
}

// sccFix explains how to fix one violation.
func sccFix(v sccViolation) string {
	f, r := strings.ToLower(v.Field), strings.ToLower(v.Reason)
	switch {
	case strings.HasSuffix(f, "runasuser"):
		return fmt.Sprintf("runAsUser %s isn't allowed (%s): remove runAsUser and let OpenShift assign a user ID from the namespace's range; the image must work as an arbitrary non-root user", v.Value, v.Reason)
	case strings.HasSuffix(f, "runasgroup"), strings.HasSuffix(f, "fsgroup"), strings.Contains(f, "supplementalgroups"):
		return fmt.Sprintf("%s %s isn't allowed (%s): remove it or use a value from the namespace's range", lastPathPart(v.Field), v.Value, v.Reason)
	case strings.HasSuffix(f, "privileged"):
		return "privileged containers aren't allowed: remove privileged: true"
	case strings.Contains(f, "capabilities"):
		return fmt.Sprintf("capability %s can't be added: remove it from capabilities.add (restricted-v2 only allows NET_BIND_SERVICE)", strings.Trim(v.Value, `"`))
	case strings.Contains(f, "hostnetwork"), strings.Contains(f, "hostpid"), strings.Contains(f, "hostipc"),
		strings.Contains(f, "hostport"), strings.Contains(r, "hostpath"), strings.Contains(strings.ToLower(v.Value), "hostpath"):
		return fmt.Sprintf("host access isn't allowed for ordinary workloads (%s: %s): remove it", lastPathPart(v.Field), v.Reason)
	case strings.Contains(f, "allowprivilegeescalation"):
		return "allowPrivilegeEscalation must be false: set it to false"
	case strings.Contains(f, "selinux"):
		return fmt.Sprintf("SELinux options %s aren't allowed (%s): remove seLinuxOptions", v.Value, v.Reason)
	case strings.Contains(f, "volumes"):
		return fmt.Sprintf("volume type %s isn't allowed (%s): use a ConfigMap, Secret, PVC or emptyDir volume", v.Value, v.Reason)
	default:
		return fmt.Sprintf("%s = %s: %s", v.Field, v.Value, v.Reason)
	}
}

func lastPathPart(field string) string {
	return field[strings.LastIndex(field, ".")+1:]
}

// sccDetail explains a parsed SCC rejection.
func sccDetail(rej sccRejection) string {
	var sb strings.Builder
	sb.WriteString("Pods are rejected by OpenShift Security Context Constraints (SCC). ")
	if len(rej.Usable) == 0 {
		sb.WriteString("No SCC is usable by the pod's service account. ")
	} else {
		fmt.Fprintf(&sb, "The SCCs the pod's service account may use (%s) reject: ", strings.Join(rej.Usable, ", "))
		var fixes []string
		for _, v := range rej.Violations {
			fixes = append(fixes, sccFix(v))
		}
		fixes = dedupe(fixes)
		if len(fixes) == 0 {
			sb.WriteString("see the evidence. ")
		} else {
			sb.WriteString(strings.Join(fixes, "; ") + ". ")
		}
	}
	sb.WriteString("Fixing the pod spec is better than granting a more permissive SCC (such as anyuid) to the service account, which weakens isolation and needs a cluster admin.")
	return sb.String()
}

// ── Permission errors from non-root / random-UID containers ──────────────────

var permissionDeniedRe = regexp.MustCompile(`(?i)permission denied|operation not permitted|\beacces\b|read-only file system`)

// hasPermissionError reports whether any log line shows a filesystem permission error.
func hasPermissionError(lines []string) bool {
	for _, l := range lines {
		if permissionDeniedRe.MatchString(l) {
			return true
		}
	}
	return false
}
