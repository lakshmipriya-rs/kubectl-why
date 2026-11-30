# Changelog

All notable changes to kubectl-why are documented here.
Versions follow [Semantic Versioning](https://semver.org/); while the version is 0.x, minor releases may contain breaking changes.

## [Unreleased]

### Security
- Updated `golang.org/x/net` (0.26.0 → 0.63.0), `golang.org/x/text` (0.16.0 → 0.44.0) and `golang.org/x/sys` (→ 0.50.0), fixing the known vulnerabilities Trivy reported in them (10 HIGH, 11 MEDIUM, 1 unrated, in v0.5.0 and earlier).
- New CI workflow: Trivy scans dependencies, secrets and misconfigurations on every push/PR and weekly; fixable HIGH/CRITICAL findings fail the build, and the full report goes to the repository's Security tab. Actions are pinned to commit SHAs.

### Changed
- Requires Go 1.26 to build (the fixed `golang.org/x/net` needs it). staticcheck in CI is now 2026.2.2.

### Added
- `CONTRIBUTING.md` and `.github/CODEOWNERS`; `.gitignore` now blocks kubeconfigs, `.env` files, keys and certificates.

## [0.5.0] - 2026-11-29

### Added
- OpenShift SCC rejections are explained setting by setting: `kubectl why deploy/<name>` lists each setting the usable SCCs rejected (runAsUser outside the namespace's range, privileged, host network/ports/paths, added capabilities, fsGroup, …) as its own evidence item, with a fix for each.
- CrashLoopBackOff explains "Permission denied" / read-only file system crashes: on OpenShift, an image built for root running under its SCC's random user ID (with the standard `chgrp -R 0 && chmod -R g=u` fix); elsewhere, the non-root user from the securityContext or `readOnlyRootFilesystem`.
- OpenShift Routes: `kubectl why route/<name>` (also in the MCP `diagnose` tool) checks router admission (host already claimed, TLS validation, invalid host, no router), that the backend Service exists, and that `spec.port.targetPort` matches a Service port (named ports resolved through the pods), then diagnoses the Service and its unhealthiest pod. Routes are read with the dynamic client, so no OpenShift client library is needed; on other clusters `route/` says Routes are OpenShift-only.
- ImagePullBackOff now says why the pull failed: tag or image not found, private repository / needs credentials, untrusted TLS certificate (self-signed CA or a TLS-intercepting proxy), registry unreachable (DNS/network), rate limit, or wrong CPU architecture.
- OpenShift ImageStreams: for failing pulls, a new `ImageStreamProblem` finding reports a missing ImageStream or tag (listing the existing tags), a failed tag import (with its error), a stream in another project (with the `system:image-puller` command), or a short image name (e.g. `myapp:latest`) not resolved because the local ImageStream's lookup policy is off (`oc set image-lookup`). ImageStreams are only read when a pull is failing.
- Eval scenario 12: nginx run as an arbitrary non-root UID, as OpenShift does.
- Eval harness for the OpenShift Developer Sandbox: `--namespace` runs every scenario in an existing project (scenario objects are labeled, and deleted before the next scenario; other objects are untouched; system namespaces are refused). New ground-truth fields `skip_if_api`, `needs_own_namespace` and `wait_for.object_event` (for failures where no pod is ever created).
- Eval scenarios 16 and 17 (OpenShift only): nginx under the SCC's random UID ("Permission denied"), and pods rejected by the SCC for `runAsUser: 0` and `privileged`.
- README: an OpenShift section.
- Eval scenarios 14 and 15: an ImageStream tag that doesn't exist, and a short image name with local lookup off. The harness replaces `__NAMESPACE__` in manifests with the scenario's namespace.
- Eval scenario 13: a Route whose backend Service doesn't exist. On kind it runs with a test-only Route CRD (`eval/testdata/route-crd.yaml`, installed in CI); the harness skips scenarios whose API (`requires_api`) the cluster doesn't serve.

## [0.4.0] - 2026-11-27

Use kubectl-why from Claude Desktop, Claude Code and other AI assistants through MCP.

### Added
- `kubectl-why mcp`: a Model Context Protocol server for Claude Desktop, Claude Code and other MCP clients, with read-only tools `diagnose`, `list_unhealthy` and `get_events`. Results are redacted and marked as untrusted cluster data; `--allowed-namespaces` limits what can be read.

### Changed
- Requires Go 1.25 to build (the MCP SDK needs it; Go 1.24 is out of support).
- `-n/--namespace` and `--kubeconfig` are accepted by subcommands too.
- Without `-n`, the namespace now comes from the current kubeconfig context (as with kubectl and `oc project`) instead of always `default`.

### Fixed
- CrashLoopBackOff was missed most of the time on newer Kubernetes (e.g. 1.35), which reports a crash-looping container as `terminated` (with restarts) for most of the back-off instead of `waiting: CrashLoopBackOff`. Both forms are now detected, using the restart policy to tell a crash loop from a container that finished, and the crashed run's logs are shown in either case.

### Internal
- The diagnosis pipeline moved from the CLI into `pkg/diagnose`, so the CLI and the MCP server share it.
- Eval harness: new `min_restarts` wait condition; the crash-loop scenario uses it so it is reliable on any Kubernetes version.

## [0.3.0] - 2026-11-27

First tagged release. kubectl-why diagnoses failing pods, workloads and Services and prints a root-cause report in which every finding cites the exact fields and events it is based on. It runs fully offline by default.

### Diagnoses

| Target | Findings |
|---|---|
| Pod | `ImagePullBackOff`, `CrashLoopBackOff` (exit code explained, last log lines of the previous run), `OOMKilled`, `SIGKILL` (exit 137 without OOM), `ProbeFailure` (probe config next to the failure, wrong port/path/timeouts explained), `MissingConfigMap`, `MissingSecret` (from kubelet errors; no Secret access needed), `UnboundPVC` (reason from the PVC's own events), `FailedScheduling` (with the pod's requests) |
| `svc/<name>` | `SelectorMismatch` (closest pod and differing label named), `NoReadyEndpoints` (plus the pod's diagnosis), `ServicePortMismatch` |
| `deploy/<name>` | `ReplicaFailure` (ResourceQuota, Pod Security, OpenShift SCC, LimitRange, webhook, missing ServiceAccount), `RolloutStuck` (new vs old ReplicaSet, rollback command) |

### Added
- Workload and Service targets: `kubectl why deploy/web`, `sts/…`, `ds/…`, `rs/…`, `job/…`, `svc/…`. For a workload, its unhealthiest pod is diagnosed and the report says which one was chosen.
- Structured evidence: each finding lists `{id, source, field, value}` items (e.g. `[E1] Pod/web status.containerStatuses[app].state.waiting.reason: ImagePullBackOff`).
- `--explain`: optional LLM analysis (local Ollama) that must cite evidence IDs; unknown IDs are dropped and uncited claims are marked low confidence.
- `--dry-run`: print the redacted payload `--explain` would send.
- `--version`, and `-o` as shorthand for `--output`.
- Eval suite: 11 broken-manifest scenarios run on a kind cluster in CI.

### Changed (breaking)
- **Rules-only is the default.** No LLM is called and no data leaves the machine unless `--explain` is passed. `--no-llm` still works but is deprecated.
- **JSON output:** `findings[].evidence` is now a list of objects (`id`, `source`, `field`, `value`) instead of strings, `llm.evidence` is replaced by `llm.evidence_ids`, and a `target` object is added.
- `--provider` accepts only `ollama`; the unimplemented `anthropic` and `openai` stubs were removed.

### Fixed
- ImagePullBackOff was reported for crash-looping pods (any `BackOff` event triggered it).
- Exit code 137 was always reported as OOMKilled; it is now `SIGKILL` unless the kernel reports an OOM kill.
- Node conditions were almost never collected.
- Rule evidence is now redacted before it is sent to an LLM or printed by `--dry-run`.
- The Ollama call had no timeout; Ctrl-C now cancels cleanly.

### Security
- Least-privilege RBAC: no access to Secrets or ConfigMaps is needed. See the README for the minimal Role.

[0.5.0]: https://github.com/lakshmipriya-rs/kubectl-why/releases/tag/v0.5.0
[0.4.0]: https://github.com/lakshmipriya-rs/kubectl-why/releases/tag/v0.4.0
[0.3.0]: https://github.com/lakshmipriya-rs/kubectl-why/releases/tag/v0.3.0
