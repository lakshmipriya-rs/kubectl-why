// SPDX-License-Identifier: MIT

package rules

import (
	"fmt"
	"strings"

	"github.com/lakshmipriya-rs/kubectl-why/pkg/collect"
)

// CheckImageStream explains failing pulls of images served by OpenShift
// ImageStreams: the stream or tag doesn't exist, the tag's import failed, the
// stream is in another project (the puller role is needed), or a short image
// name wasn't resolved through a local ImageStream because local lookup is off.
func CheckImageStream(facts *collect.PodFacts) *Finding {
	if facts.Pod == nil || len(facts.ImageRefs) == 0 {
		return nil
	}
	src := podSource(facts.Pod)
	podNS := facts.Pod.Namespace

	var (
		evidence []Evidence
		details  []string
	)
	for _, ref := range facts.ImageRefs {
		isSrc := "ImageStream/" + ref.Stream
		if ref.Namespace != podNS {
			isSrc = "ImageStream/" + ref.Namespace + "/" + ref.Stream
		}
		imageEv := Evidence{Source: src, Field: imageField(ref.Container) + ".image", Value: ref.Image}
		is := ref.Found

		var ev []Evidence
		var detail string
		switch {
		// ── short name, e.g. "myapp:latest" ──
		case !ref.Internal && is == nil:
			continue // no local ImageStream: an ordinary pull failure
		case !ref.Internal && !is.Spec.LookupPolicy.Local:
			ev = []Evidence{{Source: isSrc, Field: "spec.lookupPolicy.local", Value: "false"}}
			detail = fmt.Sprintf("Container %q uses the short image name %q. An ImageStream %q exists in this project, but its local "+
				"lookup is off, so Kubernetes tried docker.io/library/%s instead. Enable lookup with `oc set image-lookup %s`, "+
				"or use the ImageStream's full image reference%s.",
				ref.Container, ref.Image, ref.Stream, ref.Stream, ref.Stream, repoHint(is))
		case !ref.Internal && !hasTag(is, ref.Tag):
			ev = tagEvidence(isSrc, is, ref.Tag)
			detail = tagMissingDetail(ref, is)

		// ── internal registry reference ──
		case ref.Forbidden:
			ev = []Evidence{{Source: isSrc, Field: "readable", Value: "false (forbidden)"}}
			detail = pullerDetail(ref, podNS, false)
		case is == nil:
			ev = []Evidence{{Source: isSrc, Field: "exists", Value: "false"}}
			detail = fmt.Sprintf("Container %q uses an image from ImageStream %q in project %q, which doesn't exist. "+
				"Create it (with a build, `oc import-image` or `oc tag`), or fix the image reference.", ref.Container, ref.Stream, ref.Namespace)
		case ref.Tag != "" && !hasTag(is, ref.Tag):
			ev = tagEvidence(isSrc, is, ref.Tag)
			detail = tagMissingDetail(ref, is)
		case ref.Namespace != podNS:
			ev = []Evidence{{Source: isSrc, Field: "namespace", Value: ref.Namespace + " (pod is in " + podNS + ")"}}
			detail = pullerDetail(ref, podNS, true)
		default:
			continue // stream and tag exist: the pull fails for another reason (see ImagePullBackOff)
		}
		evidence = append(evidence, imageEv)
		evidence = append(evidence, ev...)
		details = append(details, detail)
	}
	if len(details) == 0 {
		return nil
	}
	return &Finding{
		Category: CategoryImageStream,
		Detail:   strings.Join(dedupe(details), " "),
		Evidence: evidence,
		Severity: "critical",
	}
}

func imageField(container string) string {
	if name, ok := strings.CutPrefix(container, "init:"); ok {
		return specField(true, name)
	}
	return specField(false, container)
}

// hasTag reports whether the stream's status has an image for tag.
func hasTag(is *collect.ImageStream, tag string) bool {
	for _, t := range is.Status.Tags {
		if t.Tag == tag && len(t.Items) > 0 {
			return true
		}
	}
	return false
}

func statusTags(is *collect.ImageStream) []string {
	var tags []string
	for _, t := range is.Status.Tags {
		if len(t.Items) > 0 {
			tags = append(tags, t.Tag)
		}
	}
	return tags
}

// importFailure returns the failed-import message for tag, if any.
func importFailure(is *collect.ImageStream, tag string) (reason, msg string, ok bool) {
	for _, t := range is.Status.Tags {
		if t.Tag != tag {
			continue
		}
		for _, c := range t.Conditions {
			if c.Type == "ImportSuccess" && c.Status == "False" {
				return c.Reason, c.Message, true
			}
		}
	}
	return "", "", false
}

func tagEvidence(isSrc string, is *collect.ImageStream, tag string) []Evidence {
	tags := statusTags(is)
	value := strings.Join(tags, ", ")
	if value == "" {
		value = "(none)"
	}
	ev := []Evidence{{Source: isSrc, Field: "status.tags", Value: value}}
	if reason, msg, ok := importFailure(is, tag); ok {
		ev = append(ev, Evidence{Source: isSrc, Field: fmt.Sprintf("status.tags[%s].conditions[ImportSuccess]", tag),
			Value: fmt.Sprintf("False, %s: %s", reason, msg)})
	}
	return ev
}

func tagMissingDetail(ref collect.ImageRef, is *collect.ImageStream) string {
	if _, msg, ok := importFailure(is, ref.Tag); ok {
		return fmt.Sprintf("Container %q uses tag %q of ImageStream %q, but importing that tag failed: %s. "+
			"Fix the source image (name, tag, or registry credentials) and re-import with `oc import-image %s:%s`.",
			ref.Container, ref.Tag, ref.Stream, msg, ref.Stream, ref.Tag)
	}
	existing := strings.Join(statusTags(is), ", ")
	if existing == "" {
		existing = "none yet"
	}
	return fmt.Sprintf("Container %q uses tag %q of ImageStream %q, which has no such tag (existing tags: %s). "+
		"A build or import must push that tag first, or use an existing tag.", ref.Container, ref.Tag, ref.Stream, existing)
}

func pullerDetail(ref collect.ImageRef, podNS string, readable bool) string {
	what := fmt.Sprintf("Container %q pulls from ImageStream %q in project %q", ref.Container, ref.Stream, ref.Namespace)
	if !readable {
		what += " (which kubectl-why may not read either)"
	}
	return what + fmt.Sprintf(", but the pod runs in project %q. Pulling across projects needs the image-puller role: "+
		"`oc policy add-role-to-user system:image-puller system:serviceaccount:%s:default -n %s` "+
		"(use the pod's service account if it isn't default).", podNS, podNS, ref.Namespace)
}

func repoHint(is *collect.ImageStream) string {
	if is.Status.DockerImageRepository == "" {
		return ""
	}
	return " (" + is.Status.DockerImageRepository + ":<tag>)"
}
