// Package nsconfig derives per-namespace kubetrust settings from namespace
// labels and annotations. Parsing is fail-open by design: callers convert
// parse warnings into log events and proceed with defaults (spec §6.3).
package nsconfig

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	LabelEnabled      = "kubetrust"
	LabelValueEnabled = "enabled"
	AnnotExclusions   = "kubetrust.io/exclude-workloads"
	AnnotMountPaths   = "kubetrust.io/mount-paths"
)

// canonicalKinds are the kinds the webhook intercepts (spec §6.1).
var canonicalKinds = map[string]bool{
	"Pod": true, "Job": true, "CronJob": true,
	"Deployment": true, "StatefulSet": true, "DaemonSet": true,
}

type Exclusion struct {
	Kind    string
	Pattern string
}

// ParseExclusions parses a comma-separated list of Kind/name entries. A
// trailing '*' in the name means prefix glob.
func ParseExclusions(raw string) ([]Exclusion, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []Exclusion
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kind, name, ok := strings.Cut(part, "/")
		kind, name = strings.TrimSpace(kind), strings.TrimSpace(name)
		if !ok || kind == "" || name == "" {
			return nil, fmt.Errorf("invalid exclusion entry %q: want Kind/name", part)
		}
		if !canonicalKinds[kind] {
			return nil, fmt.Errorf("invalid exclusion kind %q", kind)
		}
		out = append(out, Exclusion{Kind: kind, Pattern: name})
	}
	return out, nil
}

// Matches reports whether kind and name match this exclusion. A trailing '*'
// in the pattern is a prefix glob; "*" alone matches every name of the kind.
func (e Exclusion) Matches(kind, name string) bool {
	if e.Kind != kind {
		return false
	}
	if strings.HasSuffix(e.Pattern, "*") {
		return strings.HasPrefix(name, strings.TrimSuffix(e.Pattern, "*"))
	}
	return e.Pattern == name
}

type MountPath struct {
	MountPath string `json:"mountPath"`
	SubPath   string `json:"subPath,omitempty"` // set = single-file mount
}

// ParseMountPaths parses the kubetrust.io/mount-paths JSON annotation. An
// empty array is an error: an explicit empty override would mean "no mounts",
// which is exclusion's job, not this annotation's.
func ParseMountPaths(raw string) ([]MountPath, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []MountPath
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("invalid mount paths annotation: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("mount paths annotation must not be empty")
	}
	for i, m := range out {
		if m.MountPath == "" {
			return nil, fmt.Errorf("mount path entry %d: mountPath is required", i)
		}
	}
	return out, nil
}

type Settings struct {
	Enabled    bool
	Exclusions []Exclusion
	MountPaths []MountPath
	Warnings   []string
}

// SettingsFrom builds Settings from namespace metadata. Invalid annotation
// values become Warnings and are ignored (fail-open, spec §6.3). Exclusion
// entries are salvaged individually: one malformed entry warns and is dropped
// without discarding the valid rest of the annotation.
func SettingsFrom(meta metav1.Object) Settings {
	labels := meta.GetLabels()
	annotations := meta.GetAnnotations()
	s := Settings{Enabled: labels[LabelEnabled] == LabelValueEnabled}
	if excl, ok := annotations[AnnotExclusions]; ok {
		for _, part := range strings.Split(excl, ",") {
			parsed, err := ParseExclusions(part)
			if err != nil {
				s.Warnings = append(s.Warnings, fmt.Sprintf("%s: %v", AnnotExclusions, err))
				continue
			}
			s.Exclusions = append(s.Exclusions, parsed...)
		}
	}
	if mp, ok := annotations[AnnotMountPaths]; ok {
		parsed, err := ParseMountPaths(mp)
		if err != nil {
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s: %v", AnnotMountPaths, err))
		} else {
			s.MountPaths = parsed
		}
	}
	return s
}

// ResolverFunc adapts a function to the Resolver interface.
type ResolverFunc func(ctx context.Context, namespace string) (Settings, error)

func (f ResolverFunc) Settings(ctx context.Context, namespace string) (Settings, error) {
	return f(ctx, namespace)
}
