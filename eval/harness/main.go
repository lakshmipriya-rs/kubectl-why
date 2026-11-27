// SPDX-License-Identifier: MIT

// Command harness runs the kubectl-why evaluation suite. It applies each
// scenario to its own namespace on the current cluster (normally kind), runs
// kubectl-why, and scores the results.
//
// Prerequisites:
//   - A running cluster (kubectl context pointing at it), e.g. `kind create cluster`
//   - kubectl-why binary in PATH or supplied via --binary
//
// Example:
//
//	go run ./eval/harness --scenarios ./eval/scenarios --binary ./kubectl-why
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"
)

func main() {
	var opts Options
	flag.StringVar(&opts.ScenariosDir, "scenarios", "eval/scenarios", "Path to scenarios directory")
	flag.StringVar(&opts.Binary, "binary", "kubectl-why", "Path to kubectl-why binary")
	flag.BoolVar(&opts.UseLLM, "llm", false, "Run kubectl-why with --explain (needs its LLM provider, e.g. a local Ollama)")
	flag.DurationVar(&opts.Timeout, "timeout", 3*time.Minute, "How long to wait for each scenario's failure state")
	flag.StringVar(&opts.Filter, "run", "", "Only run scenarios whose directory name contains this string")
	flag.StringVar(&opts.Namespace, "namespace", "", "Run all scenarios in this existing namespace (e.g. an OpenShift Developer Sandbox project) instead of creating one per scenario")
	flag.Parse()

	if ns := opts.Namespace; ns != "" {
		if ns == "default" || strings.HasPrefix(ns, "kube-") || strings.HasPrefix(ns, "openshift") {
			fmt.Fprintf(os.Stderr, "refusing to run scenarios in system namespace %q\n", ns)
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "Running in existing namespace %q: each scenario's objects (labeled %s) are created, "+
			"then deleted before the next scenario. Other objects there are not touched.\n", ns, ScenarioLabel)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	results := RunAll(ctx, opts)
	PrintTable(results)

	// Exit non-zero if any scenario failed, so CI can gate on the suite.
	failed := 0
	for _, r := range results {
		if !r.Passed() {
			failed++
		}
	}
	if len(results) == 0 {
		fmt.Fprintln(os.Stderr, "no scenarios matched")
		os.Exit(1)
	}
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "%d of %d scenarios failed\n", failed, len(results))
		os.Exit(1)
	}
}
