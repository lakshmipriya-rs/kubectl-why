// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

func TestPrepareManifest(t *testing.T) {
	raw := []byte(`---
# only a comment
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  labels: {app: web}
spec:
  selector: {matchLabels: {app: web}}
  template:
    metadata:
      labels: {app: web}
    spec:
      containers:
        - name: app
          image: image-registry.openshift-image-registry.svc:5000/__NAMESPACE__/myapp:v2
---
apiVersion: v1
kind: Pod
metadata: {name: bare}
spec:
  containers: [{name: c, image: busybox}]
status:
  phase: Pending
`)
	out, err := prepareManifest(raw, "alice-dev", "05-x")
	if err != nil {
		t.Fatal(err)
	}
	// Read the output back as a YAML stream, the way kubectl does.
	var objs []map[string]any
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)
	for {
		var obj map[string]any
		if err := dec.Decode(&obj); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("output is not a valid YAML stream: %v\n%s", err, out)
		}
		objs = append(objs, obj)
	}
	if len(objs) != 2 {
		t.Fatalf("expected 2 objects (comment-only document dropped), got %d:\n%s", len(objs), out)
	}
	deploy, pod := objs[0], objs[1]
	labels := func(obj map[string]any, path ...string) map[string]any {
		cur := obj
		for _, p := range path {
			cur = cur[p].(map[string]any)
		}
		return cur["labels"].(map[string]any)
	}
	if l := labels(deploy, "metadata"); l[ScenarioLabel] != "05-x" || l["app"] != "web" {
		t.Errorf("deployment labels = %v", l)
	}
	if l := labels(deploy, "spec", "template", "metadata"); l[ScenarioLabel] != "05-x" || l["app"] != "web" {
		t.Errorf("pod template labels = %v", l)
	}
	if sel := deploy["spec"].(map[string]any)["selector"].(map[string]any)["matchLabels"].(map[string]any); len(sel) != 1 {
		t.Errorf("selector must not change: %v", sel)
	}
	if !strings.Contains(string(out), "/alice-dev/myapp:v2") || strings.Contains(string(out), NamespacePlaceholder) {
		t.Error("namespace placeholder not replaced")
	}
	if l := labels(pod, "metadata"); l[ScenarioLabel] != "05-x" {
		t.Errorf("pod without labels should get the scenario label: %v", l)
	}
	if pod["status"] == nil {
		t.Error("status (used by the OpenShift stand-ins on kind) must be kept")
	}
}

func TestPrepareManifest_InvalidYAML(t *testing.T) {
	if _, err := prepareManifest([]byte("kind: Pod\n  bad: [indent"), "ns", "s"); err == nil {
		t.Error("expected an error for invalid YAML")
	}
}
