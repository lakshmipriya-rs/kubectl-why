// SPDX-License-Identifier: MIT

package collect

import (
	corev1 "k8s.io/api/core/v1"
)

// OwnerChain holds the ownership ancestry of a pod (e.g. Pod → ReplicaSet → Deployment).
type OwnerChain struct {
	ReplicaSetName string
	DeploymentName string
	// Raw owner references at each level for future revision-diff support.
	ReplicaSetLabels map[string]string
	DeploymentLabels map[string]string
}

// PodFacts is the raw data collected about a failing pod.
// It never contains Secret or ConfigMap contents – only their names.
type PodFacts struct {
	Pod          *corev1.Pod
	Events       []corev1.Event
	CurrentLogs  map[string]string // container name -> last ~100 lines
	PreviousLogs map[string]string // container name -> last ~100 lines (--previous)

	Owner OwnerChain

	// Names only – contents are NEVER collected.
	RelatedConfigMaps []string
	RelatedSecrets    []string

	// PVCs referenced by the pod's volumes that exist.
	PVCs []corev1.PersistentVolumeClaim
	// MissingPVCs are claim names the pod references that don't exist.
	MissingPVCs []string
	// PVCEvents holds events about each referenced PVC that is not Bound,
	// keyed by claim name (e.g. ProvisioningFailed).
	PVCEvents map[string][]corev1.Event

	// ImageRefs are the ImageStreams (OpenShift) behind containers whose
	// image pull is failing. Empty on other clusters or when pulls succeed.
	ImageRefs []ImageRef

	// Conditions of the node the pod is assigned to (empty if unscheduled).
	NodeConditions []corev1.NodeCondition
}
