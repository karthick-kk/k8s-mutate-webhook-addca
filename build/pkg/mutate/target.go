package mutate

import (
	"encoding/json"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
)

// Target is the normalized mutation target: the pod spec to patch and the
// JSON path prefix where it lives inside the admitted object (spec §7).
type Target struct {
	Kind     string
	PodSpec  *corev1.PodSpec
	SpecPath string
}

// ResolveTarget unmarshals the admitted object for kind into a Target.
func ResolveTarget(kind string, raw []byte) (*Target, error) {
	switch kind {
	case "Pod":
		var pod corev1.Pod
		if err := json.Unmarshal(raw, &pod); err != nil {
			return nil, fmt.Errorf("unable to unmarshal pod: %w", err)
		}
		return &Target{Kind: "Pod", PodSpec: &pod.Spec, SpecPath: "/spec"}, nil
	case "Deployment":
		var d appsv1.Deployment
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("unable to unmarshal deployment: %w", err)
		}
		return &Target{Kind: "Deployment", PodSpec: &d.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "StatefulSet":
		var s appsv1.StatefulSet
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("unable to unmarshal statefulset: %w", err)
		}
		return &Target{Kind: "StatefulSet", PodSpec: &s.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "DaemonSet":
		var d appsv1.DaemonSet
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("unable to unmarshal daemonset: %w", err)
		}
		return &Target{Kind: "DaemonSet", PodSpec: &d.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "Job":
		var j batchv1.Job
		if err := json.Unmarshal(raw, &j); err != nil {
			return nil, fmt.Errorf("unable to unmarshal job: %w", err)
		}
		return &Target{Kind: "Job", PodSpec: &j.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "CronJob":
		var c batchv1.CronJob
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("unable to unmarshal cronjob: %w", err)
		}
		return &Target{Kind: "CronJob", PodSpec: &c.Spec.JobTemplate.Spec.Template.Spec, SpecPath: "/spec/jobTemplate/spec/template/spec"}, nil
	default:
		return nil, fmt.Errorf("unsupported kind %q", kind)
	}
}
