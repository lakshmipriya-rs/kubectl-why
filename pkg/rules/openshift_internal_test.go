// SPDX-License-Identifier: MIT

package rules

import (
	"reflect"
	"strings"
	"testing"
)

// Message formats as produced by OpenShift 4.x SCC admission (via the
// ReplicaSet's FailedCreate event).
const (
	sccRunAsRoot = `pods "web-6d4c9f8b7-" is forbidden: unable to validate against any security context constraint: ` +
		`[provider "anyuid": Forbidden: not usable by user or serviceaccount, ` +
		`provider restricted-v2: .spec.securityContext.fsGroup: Invalid value: []int64{1000}: 1000 is not an allowed group, ` +
		`spec.containers[0].securityContext.runAsUser: Invalid value: 0: must be in the ranges: [1000650000, 1000659999], ` +
		`provider "restricted": Forbidden: not usable by user or serviceaccount, ` +
		`provider "nonroot-v2": Forbidden: not usable by user or serviceaccount, ` +
		`provider "privileged": Forbidden: not usable by user or serviceaccount]`

	sccHostAccess = `pods "agent-x" is forbidden: unable to validate against any security context constraint: ` +
		`[provider "anyuid": Forbidden: not usable by user or serviceaccount, ` +
		`spec.volumes[0]: Invalid value: "hostPath": hostPath volumes are not allowed to be used, ` +
		`provider restricted-v2: spec.securityContext.hostNetwork: Invalid value: true: Host network is not allowed to be used, ` +
		`spec.containers[0].securityContext.privileged: Invalid value: true: Privileged containers are not allowed, ` +
		`spec.containers[0].securityContext.capabilities.add: Invalid value: "NET_ADMIN": capability may not be added, ` +
		`spec.volumes[0]: Invalid value: "hostPath": hostPath volumes are not allowed to be used]`

	sccNoneUsable = `pods "x" is forbidden: unable to validate against any security context constraint: ` +
		`[provider "anyuid": Forbidden: not usable by user or serviceaccount, provider "restricted-v2": Forbidden: not usable by user or serviceaccount]`
)

func TestParseSCCRejection_RunAsRoot(t *testing.T) {
	rej, ok := parseSCCRejection(sccRunAsRoot)
	if !ok {
		t.Fatal("not recognized as an SCC rejection")
	}
	if !reflect.DeepEqual(rej.Usable, []string{"restricted-v2"}) {
		t.Errorf("Usable = %v, want [restricted-v2]", rej.Usable)
	}
	want := []sccViolation{
		{Field: "spec.securityContext.fsGroup", Value: "[]int64{1000}", Reason: "1000 is not an allowed group"},
		{Field: "spec.containers[0].securityContext.runAsUser", Value: "0", Reason: "must be in the ranges: [1000650000, 1000659999]"},
	}
	if !reflect.DeepEqual(rej.Violations, want) {
		t.Errorf("Violations =\n%+v\nwant\n%+v", rej.Violations, want)
	}
}

func TestParseSCCRejection_HostAccess(t *testing.T) {
	rej, ok := parseSCCRejection(sccHostAccess)
	if !ok {
		t.Fatal("not recognized")
	}
	// The volume violation listed outside a provider (OpenShift does that for
	// volumes) is attributed to anyuid's chunk, which is "not usable"; the
	// same violation from restricted-v2 must still be found, and only once.
	var fields []string
	for _, v := range rej.Violations {
		fields = append(fields, v.Field)
	}
	want := []string{
		"spec.securityContext.hostNetwork",
		"spec.containers[0].securityContext.privileged",
		"spec.containers[0].securityContext.capabilities.add",
		"spec.volumes[0]",
	}
	if !reflect.DeepEqual(fields, want) {
		t.Errorf("fields = %v, want %v", fields, want)
	}
	if !reflect.DeepEqual(rej.Usable, []string{"restricted-v2"}) {
		t.Errorf("Usable = %v", rej.Usable)
	}
}

func TestParseSCCRejection_NoneUsableAndOtherMessages(t *testing.T) {
	rej, ok := parseSCCRejection(sccNoneUsable)
	if !ok || len(rej.Usable) != 0 || len(rej.Violations) != 0 {
		t.Errorf("got %+v, %v; want recognized with nothing usable", rej, ok)
	}
	if _, ok := parseSCCRejection(`pods "x" is forbidden: exceeded quota: pods`); ok {
		t.Error("a quota error is not an SCC rejection")
	}
}

func TestSCCDetail(t *testing.T) {
	rej, _ := parseSCCRejection(sccHostAccess)
	d := sccDetail(rej)
	for _, want := range []string{
		"may use (restricted-v2)",
		"host access isn't allowed",
		"privileged containers aren't allowed",
		"capability NET_ADMIN can't be added",
		"hostPath volumes are not allowed",
		"better than granting a more permissive SCC",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("detail should contain %q:\n%s", want, d)
		}
	}
	rej, _ = parseSCCRejection(sccRunAsRoot)
	if d := sccDetail(rej); !strings.Contains(d, "runAsUser 0 isn't allowed (must be in the ranges: [1000650000, 1000659999])") {
		t.Errorf("runAsUser fix missing or wrong:\n%s", d)
	}
	if d := sccDetail(sccRejection{}); !strings.Contains(d, "No SCC is usable") {
		t.Errorf("unexpected detail for no usable SCC: %s", d)
	}
}

func TestHasPermissionError(t *testing.T) {
	yes := []string{
		`nginx: [emerg] mkdir() "/var/cache/nginx/client_temp" failed (13: Permission denied)`,
		"chown: /data: Operation not permitted",
		"Error: EACCES: permission denied, open '/app/logs/out.log'",
		"touch: /etc/app.conf: Read-only file system",
	}
	for _, l := range yes {
		if !hasPermissionError([]string{"starting", l}) {
			t.Errorf("should detect: %q", l)
		}
	}
	if hasPermissionError([]string{"connection refused", "FATAL: config missing", "access denied for user 'root'@'db'"}) {
		t.Error("database 'access denied' and other errors are not filesystem permission errors")
	}
}
