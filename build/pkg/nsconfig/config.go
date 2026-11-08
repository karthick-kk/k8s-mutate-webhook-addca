// Package nsconfig derives per-namespace kubetrust settings from namespace
// labels and annotations. Parsing is fail-open by design: callers convert
// parse warnings into log events and proceed with defaults (spec §6.3).
package nsconfig

import (
	"fmt"
	"strings"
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
