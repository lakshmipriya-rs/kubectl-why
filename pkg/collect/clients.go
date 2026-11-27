// SPDX-License-Identifier: MIT

package collect

import (
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// Clients bundles the API clients kubectl-why reads with.
type Clients struct {
	// Kube reads built-in Kubernetes objects.
	Kube kubernetes.Interface
	// Dynamic reads objects that aren't built into Kubernetes, such as
	// OpenShift Routes. May be nil, in which case those features are skipped.
	Dynamic dynamic.Interface
}
