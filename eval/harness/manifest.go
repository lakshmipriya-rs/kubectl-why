// SPDX-License-Identifier: MIT

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"

	"sigs.k8s.io/yaml"
)

// ScenarioLabel is added to every object a scenario creates, and to the pod
// templates of workloads, so the harness only ever looks at (and deletes)
// its own pods, even in a namespace shared with other workloads.
const ScenarioLabel = "kubectl-why.eval/scenario"

var docSeparator = regexp.MustCompile(`(?m)^---\s*$`)

// prepareManifest replaces the namespace placeholder and labels every object
// (and pod template) with the scenario name. It returns a YAML stream.
func prepareManifest(raw []byte, namespace, scenario string) ([]byte, error) {
	raw = bytes.ReplaceAll(raw, []byte(NamespacePlaceholder), []byte(namespace))

	var docs [][]byte
	for i, part := range docSeparator.Split(string(raw), -1) {
		js, err := yaml.YAMLToJSON([]byte(part))
		if err != nil {
			return nil, fmt.Errorf("document %d: %w", i, err)
		}
		var obj map[string]any
		if err := json.Unmarshal(js, &obj); err != nil {
			return nil, fmt.Errorf("document %d: %w", i, err)
		}
		if obj == nil {
			continue // only comments
		}
		addLabel(obj, "metadata", scenario)
		if spec, ok := obj["spec"].(map[string]any); ok {
			if tmpl, ok := spec["template"].(map[string]any); ok {
				addLabel(tmpl, "metadata", scenario)
			}
		}
		// Emit YAML, not JSON: kubectl reads a stream that starts with "{" as
		// pure JSON and then fails on the "---" separators.
		out, err := yaml.Marshal(obj)
		if err != nil {
			return nil, err
		}
		docs = append(docs, out)
	}
	return bytes.Join(docs, []byte("---\n")), nil
}

// addLabel sets ScenarioLabel in obj[metaKey].labels, creating maps as needed.
func addLabel(obj map[string]any, metaKey, scenario string) {
	meta, _ := obj[metaKey].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
		obj[metaKey] = meta
	}
	labels, _ := meta["labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
		meta["labels"] = labels
	}
	labels[ScenarioLabel] = scenario
}
