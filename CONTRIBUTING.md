# Contributing to kubectl-why

Thanks for helping! Bug reports, new rules and eval scenarios are all welcome.

## Before you start

- For anything bigger than a small fix, open an issue first so we can agree on the approach.
- kubectl-why is **read-only**: it must never modify a cluster.
- Anything that can leave the machine (LLM prompt, MCP results, `--dry-run`) must go through `pkg/redact`.
- **Never commit real cluster data:** no kubeconfigs, tokens, internal host names, or logs and events from a real cluster. Test fixtures use made-up values.

## Build and test

You need Go (the version in `go.mod`), and for the eval suite, Docker with [kind](https://kind.sigs.k8s.io/).

```bash
go build -o kubectl-why .
gofmt -l . && go vet ./... && go test -race ./... && staticcheck ./...
```

`gofmt -l .` must print nothing. CI runs the same checks, plus the eval suite on kind and a Trivy scan.

## Adding a rule

1. Add the rule in `pkg/rules/` and register it in `engine.go` (pod rules), `service.go`, `deployment.go` or `route.go`.
2. Every claim needs **evidence**: `Evidence{Source, Field, Value}` pointing at the exact object and field it comes from.
3. Add unit tests, including cases where the rule must **not** fire.
4. Add an eval scenario in `eval/scenarios/NN-name/` (a broken `manifest.yaml` and a `ground-truth.json`); see [`eval/README.md`](eval/README.md).
5. Update the "Supported failure modes" table in the README and the `[Unreleased]` section of `CHANGELOG.md`.

## Pull requests

- Keep each PR to one change, with a clear description of what and why.
- CI must be green.
- Sign-off isn't required; just make sure you have the right to contribute the code.

## Reporting a security issue

Please don't open a public issue for security problems (for example, data that redaction misses). Use GitHub's **Security → Report a vulnerability** on this repository instead.

## Releases

Maintainers release by pushing a `vX.Y.Z` tag on `main`; see the release workflow in `.github/workflows/release.yml`.
