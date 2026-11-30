# Eval Suite

The eval suite applies deliberately broken manifests to a [kind](https://kind.sigs.k8s.io/) cluster, runs `kubectl-why` against the failing pod, and scores the JSON output.

Each scenario runs in its own namespace (`why-eval-<scenario>`), which is deleted afterwards, so scenarios never pick up each other's pods or anything in `default`.

## Scoring

| Metric | Points |
|--------|--------|
| Expected category present in `findings` | 1 |
| Each fix keyword present in the output | 0.5 |
| Each must-not-hallucinate term present | −1 |

A scenario **passes** when it ran without errors, the expected category was reported, and no must-not-hallucinate term appeared. The harness exits non-zero if any scenario fails, so it can gate CI.

## Running

```bash
# 1. Start a kind cluster
kind create cluster --name why-eval

# 2. Build kubectl-why
go build -o kubectl-why .

# 3. Run all scenarios (rules-only, no LLM)
go run ./eval/harness --scenarios ./eval/scenarios --binary ./kubectl-why

# Run one scenario, or also test the LLM analysis (--explain)
go run ./eval/harness --binary ./kubectl-why --run 04
go run ./eval/harness --binary ./kubectl-why --llm

# 4. Clean up
kind delete cluster --name why-eval
```

### Behind a TLS-intercepting proxy

If pods sit in `ImagePullBackOff` with `x509: certificate signed by unknown authority`, kind's containerd doesn't trust your network's proxy certificate. Pull the images on the host and load them into kind instead (the manifests use `imagePullPolicy: IfNotPresent`):

```bash
docker pull --platform linux/amd64 busybox:1.36
docker save --platform linux/amd64 busybox:1.36 -o busybox.tar
kind load image-archive busybox.tar --name why-eval
```

(`kind load docker-image` can fail on multi-architecture images with `content digest … not found`; saving a single platform avoids that. A `mismatched image rootfs` warning from `kind load image-archive` is harmless.)

The scenarios use the official `busybox:1.36` image, plus `nginx:1.27` for scenario 12 (scenario 01's image tag is meant not to exist). Load both the same way:

```bash
docker pull --platform linux/amd64 nginx:1.27
docker save --platform linux/amd64 nginx:1.27 -o nginx.tar
kind load image-archive nginx.tar --name why-eval
```

| Flag | Default | Description |
|------|---------|-------------|
| `--scenarios` | `eval/scenarios` | Scenarios directory |
| `--binary` | `kubectl-why` | kubectl-why binary to test |
| `--run` | _(all)_ | Only scenarios whose directory name contains this |
| `--llm` | `false` | Run kubectl-why with `--explain` (needs a local Ollama) |
| `--timeout` | `3m` | Per-scenario wait for the failure state |
| `--namespace` | _(none)_ | Run every scenario in this **existing** namespace instead of creating one per scenario (for clusters where you can't create namespaces, like the Developer Sandbox) |

## Scenarios

| # | Name | Expected category |
|---|------|------------------|
| 01 | bad-image | `ImagePullBackOff` |
| 02 | oomkilled | `OOMKilled` |
| 03 | unschedulable | `FailedScheduling` |
| 04 | liveness-sigkill | `SIGKILL` |
| 05 | crashloop (as `deploy/crashy`) | `CrashLoopBackOff` |
| 06 | readiness-404 (as `deploy/web`) | `ProbeFailure` |
| 07 | missing-configmap (as `deploy/config-app`) | `MissingConfigMap` |
| 08 | missing-secret-volume | `MissingSecret` |
| 09 | unbound-pvc | `UnboundPVC` |
| 10 | service-selector (as `svc/web`) | `SelectorMismatch` |
| 11 | quota-failedcreate (as `deploy/api`) | `ReplicaFailure` |
| 12 | nonroot-permission (as `deploy/web-nonroot`) | `CrashLoopBackOff` (permission error explained) |
| 13 | route-backend (as `route/web`, OpenShift) | `RouteBackendMissing` |
| 14 | imagestream-tag (as `deploy/myapp`, OpenShift) | `ImageStreamProblem` (missing tag) |
| 15 | imagestream-lookup (OpenShift) | `ImageStreamProblem` (local lookup off) |
| 16 | openshift-random-uid (OpenShift only) | `CrashLoopBackOff` (SCC random UID explained) |
| 17 | openshift-scc-root (OpenShift only) | `ReplicaFailure` (each SCC violation listed) |

### OpenShift scenarios on kind

Scenarios with `"requires_api"` (e.g. `"route.openshift.io/v1"`) are **skipped** on clusters that don't serve that API. To run the OpenShift scenarios on kind, install the test-only stand-ins for the Route and ImageStream APIs first (CI does this). **Never apply them to OpenShift**, which has the real APIs:

```bash
kubectl apply -f eval/testdata/
```

A manifest can refer to its own namespace as `__NAMESPACE__` (e.g. in an internal registry image path); the harness replaces it before applying.

## Running on OpenShift (Developer Sandbox)

The [Red Hat Developer Sandbox](https://developers.redhat.com/developer-sandbox) gives you a free OpenShift project. You can't create namespaces there, so run the suite inside your project with `--namespace`:

1. Log in: in the OpenShift web console, click your name → **Copy login command**, and run the `oc login --token=… --server=…` command it shows.
2. Find your project (usually `<username>-dev`):
   ```bash
   oc project -q
   ```
3. Build kubectl-why and run the suite in that project:
   ```bash
   go build -o kubectl-why .
   go run ./eval/harness --binary ./kubectl-why --namespace "$(oc project -q)"
   ```

What happens:
- Each scenario's objects are labeled `kubectl-why.eval/scenario=<name>`, used, then deleted (and waited for) before the next scenario. Nothing else in your project is touched, and system namespaces (`default`, `kube-*`, `openshift*`) are refused.
- **Skipped:** 03 and 11 (they need their own namespace: a ResourceQuota, or no quota at all), and 12 (replaced on OpenShift by 16, since setting `runAsUser` yourself is rejected by the SCC).
- **Only on OpenShift:** 16 (random-UID "Permission denied") and 17 (SCC rejection) check the OpenShift-specific explanations for real. 13–15 run against the real Route and ImageStream APIs, router and image import.
- Images come from Docker Hub, which rate-limits anonymous pulls; if a scenario fails with `toomanyrequests`, run it again later with `--run <number>`.

## Adding a scenario

Create `eval/scenarios/NN-name/` with:

- `manifest.yaml`: the broken workload. **Do not set `metadata.namespace`**; the harness applies it into the scenario's namespace.
- `ground-truth.json`:

```json
{
  "scenario": "NN-name",
  "description": "What is broken",
  "expected_category": "OOMKilled",
  "fix_keywords": ["memory", "limit"],
  "must_not_hallucinate": ["ImagePullBackOff"],
  "pod_selector": "app=web",
  "requires_api": "route.openshift.io/v1",
  "skip_if_api": "security.openshift.io/v1",
  "needs_own_namespace": false,
  "target": "deploy/web",
  "wait_for": {
    "pod_phase": "Pending",
    "container_waiting_reason": "ImagePullBackOff",
    "container_terminated_reason": "OOMKilled",
    "exit_code": 137,
    "event_reason": "FailedScheduling",
    "min_restarts": 2,
    "object_event": {"kind": "ReplicaSet", "reason": "FailedCreate"}
  }
}
```

All `wait_for` fields are optional, but set at least one. Every field that is set must match. Container conditions match on any container or init container, including its previous (restarted) state. For crash loops, prefer `min_restarts` plus `exit_code` over `container_waiting_reason: CrashLoopBackOff`: newer Kubernetes versions (e.g. 1.35) report a crash-looping container as `terminated` for most of the back-off, so the waiting reason is only visible briefly. `pod_selector` is only needed when a scenario creates several pods. `target` is passed to kubectl-why instead of the failing pod's name, to test workload targets such as `deploy/web`.

`object_event` waits for an event on any object of that kind instead of for a pod, for failures where no pod is ever created; it needs `target`. `skip_if_api` skips a scenario on clusters serving that API, and `needs_own_namespace` skips it with `--namespace`.

`go test ./eval/...` checks that every scenario's files are valid.
