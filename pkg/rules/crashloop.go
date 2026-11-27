// SPDX-License-Identifier: MIT

package rules

import (
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
)

const (
	// crashLogLines is how many trailing log lines of the previous run are
	// shown as evidence. The full tail is still available to --explain.
	crashLogLines = 5
	// maxLogLineLen truncates very long log lines (e.g. JSON blobs).
	maxLogLineLen = 300
)

// CheckCrashLoopBackOff detects containers that keep crashing and are being
// restarted with back-off. Evidence includes how the last run ended and the
// last lines it logged; the detail explains common exit codes.
//
// Kubernetes reports a crash loop in two ways, depending on version and
// timing: as state.waiting.reason=CrashLoopBackOff (the crashed run is in
// lastState), or, as Kubernetes 1.35 does for most of the back-off, as
// state.terminated with restartCount > 0 (the crashed run is the current
// state). Both are detected.
func CheckCrashLoopBackOff(facts *collect.PodFacts) *Finding {
	if facts.Pod == nil {
		return nil
	}
	src := podSource(facts.Pod)

	var (
		evidence []Evidence
		detail   string
	)
	check := func(init bool, statuses []corev1.ContainerStatus) {
		for _, cs := range statuses {
			f := statusField(init, cs.Name)
			var (
				last     *corev1.ContainerStateTerminated
				lastIsLS bool // the crashed run is in lastState (waiting) vs state (terminated)
			)
			switch {
			case cs.State.Waiting != nil && cs.State.Waiting.Reason == "CrashLoopBackOff":
				last, lastIsLS = cs.LastTerminationState.Terminated, true
				evidence = append(evidence, Evidence{Source: src, Field: f + ".state.waiting.reason", Value: "CrashLoopBackOff"})
			case cs.State.Terminated != nil && cs.RestartCount > 0 && willRestart(facts.Pod, init, cs.State.Terminated):
				last = cs.State.Terminated
			default:
				continue
			}
			evidence = append(evidence, Evidence{Source: src, Field: f + ".restartCount", Value: strconv.Itoa(int(cs.RestartCount))})
			if last != nil {
				t := termination{init: init, container: cs.Name, last: lastIsLS, state: last}
				evidence = append(evidence, t.evidence(src)...)
			}

			// The crashed run's logs: "previous" while waiting for a restart,
			// "current" while the terminated container is still the current one.
			logKey := cs.Name
			if init {
				logKey = collect.InitLogKey(cs.Name)
			}
			logs, logField := facts.PreviousLogs[logKey], fmt.Sprintf("logs[%s].previous", cs.Name)
			if !lastIsLS {
				logs, logField = facts.CurrentLogs[logKey], fmt.Sprintf("logs[%s]", cs.Name)
			}
			logLines := tailLines(logs, crashLogLines)
			for _, line := range logLines {
				evidence = append(evidence, Evidence{Source: src, Field: logField, Value: line})
			}

			// Explain the first crashing container; others are in the evidence.
			if detail == "" {
				detail = crashDetail(last, len(logLines) > 0)
				if hasPermissionError(logLines) {
					hint, ev := permissionHint(facts.Pod, init, cs.Name, logLines, src)
					detail += " " + hint
					evidence = append(evidence, ev...)
				}
			}
		}
	}
	check(true, facts.Pod.Status.InitContainerStatuses)
	check(false, facts.Pod.Status.ContainerStatuses)

	if len(evidence) == 0 {
		return nil
	}

	return &Finding{
		Category: CategoryCrashLoopBackOff,
		Detail:   detail,
		Evidence: evidence,
		Severity: "critical",
	}
}

// crashDetail explains the crash from how the last run ended.
func crashDetail(last *corev1.ContainerStateTerminated, hasLogs bool) string {
	var sb strings.Builder
	sb.WriteString("A container keeps crashing and Kubernetes is waiting (back-off) before restarting it. ")

	switch {
	case last == nil:
		sb.WriteString("How the last run ended is unknown.")
	case last.Reason == "OOMKilled":
		sb.WriteString("Each run is killed by the OOM killer: see the OOMKilled finding.")
	case last.ExitCode == exitCodeSIGKILL:
		sb.WriteString("Each run is killed with SIGKILL (exit 137): see the SIGKILL finding.")
	case last.ExitCode == 0:
		sb.WriteString("The main process exits successfully (exit 0), but the pod restarts it. " +
			"A long-running container must not exit; for run-to-completion work use a Job.")
	case last.ExitCode == 127:
		sb.WriteString("Exit 127: the command was not found. Check command/args and that the binary exists in the image.")
	case last.ExitCode == 126:
		sb.WriteString("Exit 126: the command cannot be executed. Check its file permissions and that it is not a directory.")
	case last.ExitCode == 139:
		sb.WriteString("Exit 139: the application crashed with a segmentation fault (SIGSEGV).")
	case last.ExitCode == 143:
		sb.WriteString("Exit 143: the process was stopped with SIGTERM.")
	default:
		fmt.Fprintf(&sb, "The application exits with code %d.", last.ExitCode)
	}

	if hasLogs {
		sb.WriteString(" The last lines it logged before exiting are in the evidence.")
	} else {
		sb.WriteString(" The previous run produced no log output.")
	}
	return sb.String()
}

// tailLines returns up to n last non-empty lines of logs, each truncated to
// maxLogLineLen characters.
func tailLines(logs string, n int) []string {
	var lines []string
	for _, l := range strings.Split(logs, "\n") {
		l = strings.TrimRight(l, "\r \t")
		if l == "" {
			continue
		}
		if r := []rune(l); len(r) > maxLogLineLen {
			l = string(r[:maxLogLineLen]) + "…" // cut on a character boundary
		}
		lines = append(lines, l)
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// willRestart reports whether Kubernetes will restart a container that ended
// with t, given the pod's restartPolicy. Init containers are only re-run
// after a failure.
func willRestart(pod *corev1.Pod, init bool, t *corev1.ContainerStateTerminated) bool {
	switch pod.Spec.RestartPolicy {
	case corev1.RestartPolicyNever:
		return false
	case corev1.RestartPolicyOnFailure:
		return t.ExitCode != 0
	default: // Always (also the default when unset)
		return !init || t.ExitCode != 0
	}
}

// permissionHint explains a crash whose logs show a filesystem permission
// error: typically an image built to run as root, started as a non-root
// (on OpenShift: random) user ID, or a read-only root filesystem.
func permissionHint(pod *corev1.Pod, init bool, container string, logLines []string, src string) (string, []Evidence) {
	var ev []Evidence
	scc := pod.Annotations[sccAnnotation]
	if scc != "" {
		ev = append(ev, Evidence{Source: src, Field: "metadata.annotations[" + sccAnnotation + "]", Value: scc})
	}
	c := findContainer(pod, init, container)
	uid, readOnlyRoot := effectiveUser(pod, c)
	if uid != nil {
		ev = append(ev, Evidence{Source: src, Field: specField(init, container) + ".securityContext.runAsUser (effective)", Value: fmt.Sprint(*uid)})
	}

	readOnlyErr := false
	for _, l := range logLines {
		readOnlyErr = readOnlyErr || strings.Contains(strings.ToLower(l), "read-only file system")
	}
	switch {
	case readOnlyErr && readOnlyRoot:
		return "The logs show a write to a read-only file system: the container has readOnlyRootFilesystem: true. " +
			"Mount an emptyDir volume at each path the application writes (e.g. /tmp, cache directories).", ev
	case scc != "":
		return fmt.Sprintf("The logs show a permission error. On OpenShift this pod runs under SCC %q, which starts containers "+
			"with a random non-root user ID (and group 0), so an image built to run as root can't write where it expects to. "+
			"Make the image work as any user: give the directories it writes to group 0 and make them group-writable "+
			"(chgrp -R 0 <dir> && chmod -R g=u <dir> in the Dockerfile), or use an image built for non-root "+
			"(e.g. nginxinc/nginx-unprivileged instead of nginx).", scc), ev
	case uid != nil && *uid != 0:
		return fmt.Sprintf("The logs show a permission error. The container runs as non-root user %d, and the image "+
			"probably expects root or another user. Make the paths it writes owned or writable by that user (or by group 0), "+
			"or use an image built for non-root.", *uid), ev
	default:
		return "The logs show a permission error: check file ownership and permissions in the image, and the container's " +
			"securityContext (runAsUser, readOnlyRootFilesystem).", ev
	}
}

// effectiveUser returns the user ID the container runs as when set in the
// container's or pod's securityContext, and whether its root filesystem is read-only.
func effectiveUser(pod *corev1.Pod, c *corev1.Container) (*int64, bool) {
	var uid *int64
	readOnly := false
	if psc := pod.Spec.SecurityContext; psc != nil && psc.RunAsUser != nil {
		uid = psc.RunAsUser
	}
	if c != nil && c.SecurityContext != nil {
		if c.SecurityContext.RunAsUser != nil {
			uid = c.SecurityContext.RunAsUser
		}
		readOnly = c.SecurityContext.ReadOnlyRootFilesystem != nil && *c.SecurityContext.ReadOnlyRootFilesystem
	}
	return uid, readOnly
}
