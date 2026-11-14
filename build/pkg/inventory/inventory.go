// Package inventory classifies workloads in enabled namespaces by CA-mount
// status and emits watch events for status transitions (spec §8).
package inventory

import (
	"sort"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	appsinformers "k8s.io/client-go/informers/apps/v1"
	batchinformers "k8s.io/client-go/informers/batch/v1"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/tools/cache"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
)

// volumeName matches pkg/mutate's injected volume name (idempotency key).
const volumeName = "ca-certificates"

// maxDriftRefs caps the PodRef slice returned by PodsSummary; drift itself is
// counted uncapped (total/protected reflect every pod scanned).
const maxDriftRefs = 100

// nsSyncGrace bounds the startup-ordering wait in gate: if the namespace
// informer never syncs (e.g. missing RBAC), classification degrades to
// cache-miss omission instead of blocking handler delivery forever.
const nsSyncGrace = 30 * time.Second

// Workload kinds covered by the inventory (spec §8).
const (
	kindDeployment  = "Deployment"
	kindStatefulSet = "StatefulSet"
	kindDaemonSet   = "DaemonSet"
	kindJob         = "Job"
	kindCronJob     = "CronJob"
	kindPod         = "Pod"
)

type Status string

const (
	StatusProtected Status = "Protected"
	StatusMissing   Status = "Missing"
	StatusExcluded  Status = "Excluded"
)

type Workload struct {
	Kind      string    `json:"kind"` // Deployment|StatefulSet|DaemonSet|Job|CronJob
	Name      string    `json:"name"`
	Namespace string    `json:"namespace"`
	Status    Status    `json:"status"`
	Created   time.Time `json:"created"`
}

type PodRef struct {
	Kind, Name, Namespace string
}

// key identifies a workload across informer events and the baseline map.
type key struct{ Kind, Namespace, Name string }

// Inventory watches namespaces, pods and the five workload kinds on the
// shared informer factory and classifies them by CA-mount status. Workload
// snapshots are computed live from the lister caches; the baseline map only
// carries previous statuses so watch handlers can detect transitions.
type Inventory struct {
	nsInformer   coreinformers.NamespaceInformer
	podInformer  coreinformers.PodInformer
	depInformer  appsinformers.DeploymentInformer
	stsInformer  appsinformers.StatefulSetInformer
	dsInformer   appsinformers.DaemonSetInformer
	jobInformer  batchinformers.JobInformer
	cronInformer batchinformers.CronJobInformer

	bundleCM string
	stats    *stats.Engine

	prev   map[key]Status // last classified status per workload; guarded by prevMx
	prevMx sync.Mutex
}

// NewInventory registers namespace, workload-kind and pod informers on the
// factory. bundleConfigMapName is what "Protected" checks against
// (env CA_CONFIGMAP_NAME). stats may be nil (no event recording).
//
// Call factory.Start after NewInventory, then WaitForCacheSync: the informers
// are registered and their handlers wired here, so everything the factory
// knows about is started once Start runs.
func NewInventory(factory informers.SharedInformerFactory, bundleConfigMapName string, stats *stats.Engine) *Inventory {
	inv := &Inventory{
		nsInformer:   factory.Core().V1().Namespaces(),
		podInformer:  factory.Core().V1().Pods(),
		depInformer:  factory.Apps().V1().Deployments(),
		stsInformer:  factory.Apps().V1().StatefulSets(),
		dsInformer:   factory.Apps().V1().DaemonSets(),
		jobInformer:  factory.Batch().V1().Jobs(),
		cronInformer: factory.Batch().V1().CronJobs(),
		bundleCM:     bundleConfigMapName,
		stats:        stats,
		prev:         make(map[key]Status),
	}
	// Eagerly create every shared informer: generated informer accessors are
	// lazy — the factory only learns about an informer on the first Informer()
	// call. Without touching all seven here, factory.Start starts nothing and
	// WaitForCacheSync blocks forever (same pitfall as nsconfig's resolver).
	inv.nsInformer.Informer()
	inv.podInformer.Informer()
	inv.depInformer.Informer()
	inv.stsInformer.Informer()
	inv.dsInformer.Informer()
	inv.jobInformer.Informer()
	inv.cronInformer.Informer()

	// Handlers must be registered before factory.Start so the initial LIST
	// deltas seed the transition baseline. Namespaces and pods carry no
	// handlers: Workloads() and PodsSummary() re-classify from the lister
	// caches on every call, so namespace relabels are reflected without
	// replaying workload events.
	inv.watch(inv.depInformer.Informer(), extractor[*appsv1.Deployment](kindDeployment, depSpec))
	inv.watch(inv.stsInformer.Informer(), extractor[*appsv1.StatefulSet](kindStatefulSet, stsSpec))
	inv.watch(inv.dsInformer.Informer(), extractor[*appsv1.DaemonSet](kindDaemonSet, dsSpec))
	inv.watch(inv.jobInformer.Informer(), extractor[*batchv1.Job](kindJob, jobSpec))
	inv.watch(inv.cronInformer.Informer(), extractor[*batchv1.CronJob](kindCronJob, cronSpec))
	return inv
}

// spec accessor per workload kind: where the pod template lives.
func depSpec(d *appsv1.Deployment) *corev1.PodSpec  { return &d.Spec.Template.Spec }
func stsSpec(s *appsv1.StatefulSet) *corev1.PodSpec { return &s.Spec.Template.Spec }
func dsSpec(d *appsv1.DaemonSet) *corev1.PodSpec    { return &d.Spec.Template.Spec }
func jobSpec(j *batchv1.Job) *corev1.PodSpec        { return &j.Spec.Template.Spec }
func cronSpec(c *batchv1.CronJob) *corev1.PodSpec   { return &c.Spec.JobTemplate.Spec.Template.Spec }

// extractor adapts a typed workload object into the key + pod spec pair the
// upsert/delete paths need. It returns ok=false for unexpected object types
// (e.g. foreign tombstone contents), which the handlers skip.
func extractor[T metav1.Object](kind string, spec func(T) *corev1.PodSpec) func(obj any) (key, *corev1.PodSpec, bool) {
	return func(obj any) (key, *corev1.PodSpec, bool) {
		o, ok := obj.(T)
		if !ok {
			return key{}, nil, false
		}
		return key{Kind: kind, Namespace: o.GetNamespace(), Name: o.GetName()}, spec(o), true
	}
}

// watch wires add/update/delete handlers onto an informer. Add and update
// re-classify the current object; delete drops the baseline (no event).
func (inv *Inventory) watch(informer cache.SharedIndexInformer, extract func(obj any) (key, *corev1.PodSpec, bool)) {
	informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if k, spec, ok := extract(obj); ok {
				inv.upsert(k, spec)
			}
		},
		UpdateFunc: func(_, cur interface{}) {
			if k, spec, ok := extract(cur); ok {
				inv.upsert(k, spec)
			}
		},
		DeleteFunc: func(obj interface{}) {
			// DeltaFIFO delivers tombstones when the object vanished before
			// the delete was observed; unwrap to the concrete type.
			if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
				obj = tombstone.Obj
			}
			if k, _, ok := extract(obj); ok {
				inv.delete(k)
			}
		},
	})
}

// gate blocks until the namespace cache has synced (bounded by nsSyncGrace).
// The factory starts one goroutine per informer, so a workload's initial ADD
// can be delivered before the namespace informer syncs; classifying against
// the empty cache would omit the workload and lose the first-observation
// baseline that transition events compare against.
func (inv *Inventory) gate() {
	nsSynced := inv.nsInformer.Informer().HasSynced
	if nsSynced() {
		return
	}
	stop := make(chan struct{})
	timer := time.AfterFunc(nsSyncGrace, func() { close(stop) })
	defer timer.Stop()
	cache.WaitForCacheSync(stop, nsSynced)
}

// upsert re-classifies a workload and records a stats event on a status
// transition. First observations never emit: the transition contract is
// prev != new where a previous status existed.
func (inv *Inventory) upsert(k key, spec *corev1.PodSpec) {
	inv.gate()
	st, keep := inv.classify(k.Kind, k.Name, k.Namespace, spec)

	inv.prevMx.Lock()
	if !keep {
		delete(inv.prev, k) // disabled/unknown namespace: omit and reset baseline
		inv.prevMx.Unlock()
		return
	}
	prev, had := inv.prev[k]
	inv.prev[k] = st
	transition := had && prev != st
	inv.prevMx.Unlock()

	if transition {
		inv.recordEvent(k, st)
	}
}

// delete removes the transition baseline for a deleted workload (no event).
func (inv *Inventory) delete(k key) {
	inv.prevMx.Lock()
	delete(inv.prev, k)
	inv.prevMx.Unlock()
}

// recordEvent maps a status to its decision label and records it on the
// stats engine (a nil engine disables event recording).
func (inv *Inventory) recordEvent(k key, st Status) {
	if inv.stats == nil {
		return
	}
	decision := map[Status]string{
		StatusProtected: "injected",
		StatusExcluded:  "excluded",
		StatusMissing:   "missing",
	}[st]
	inv.stats.Record(stats.Event{
		Kind:      k.Kind,
		Name:      k.Name,
		Namespace: k.Namespace,
		Decision:  decision,
		Reason:    "inventory watch",
		Engine:    "inventory",
	})
}

// hasCAVolume reports whether the pod spec carries the injected volume
// pointing at the configured bundle ConfigMap.
func hasCAVolume(spec *corev1.PodSpec, bundleCM string) bool {
	for _, v := range spec.Volumes {
		if v.Name == volumeName && v.ConfigMap != nil && v.ConfigMap.Name == bundleCM {
			return true
		}
	}
	return false
}

// classify resolves a workload's status from the namespace cache and its pod
// spec. keep=false means the workload is omitted entirely: the namespace is
// absent from the cache or not enabled. Classification precedence (spec §8):
// disabled namespace → omit; excluded → Excluded; correct volume → Protected;
// else Missing.
func (inv *Inventory) classify(kind, name, namespace string, spec *corev1.PodSpec) (st Status, keep bool) {
	nsObj, err := inv.nsInformer.Lister().Get(namespace)
	if err != nil {
		return "", false // namespace gone from cache → omit
	}
	settings := nsconfig.SettingsFrom(nsObj)
	if !settings.Enabled {
		return "", false
	}
	for _, e := range settings.Exclusions {
		if e.Matches(kind, name) {
			return StatusExcluded, true
		}
	}
	if hasCAVolume(spec, inv.bundleCM) {
		return StatusProtected, true
	}
	return StatusMissing, true
}

// WaitForCacheSync blocks until all seven informer caches have synced (or
// stopCh closes), returning whether every cache made it.
func (inv *Inventory) WaitForCacheSync(stopCh <-chan struct{}) bool {
	return cache.WaitForCacheSync(stopCh,
		inv.nsInformer.Informer().HasSynced,
		inv.podInformer.Informer().HasSynced,
		inv.depInformer.Informer().HasSynced,
		inv.stsInformer.Informer().HasSynced,
		inv.dsInformer.Informer().HasSynced,
		inv.jobInformer.Informer().HasSynced,
		inv.cronInformer.Informer().HasSynced,
	)
}

// collect classifies a typed lister result into the workload snapshot.
// Package-level because methods cannot declare their own type parameters.
func collect[T metav1.Object](inv *Inventory, kind string, items []T, spec func(T) *corev1.PodSpec, out []Workload) []Workload {
	for _, o := range items {
		st, keep := inv.classify(kind, o.GetName(), o.GetNamespace(), spec(o))
		if keep {
			out = append(out, Workload{
				Kind:      kind,
				Name:      o.GetName(),
				Namespace: o.GetNamespace(),
				Status:    st,
				Created:   o.GetCreationTimestamp().Time,
			})
		}
	}
	return out
}

// Workloads returns a snapshot of every workload in enabled namespaces,
// sorted by namespace, kind, name. Computed live from the lister caches, so
// it always reflects the current cache contents.
func (inv *Inventory) Workloads() []Workload {
	var out []Workload
	if items, err := inv.depInformer.Lister().List(labels.Everything()); err == nil {
		out = collect(inv, kindDeployment, items, depSpec, out)
	}
	if items, err := inv.stsInformer.Lister().List(labels.Everything()); err == nil {
		out = collect(inv, kindStatefulSet, items, stsSpec, out)
	}
	if items, err := inv.dsInformer.Lister().List(labels.Everything()); err == nil {
		out = collect(inv, kindDaemonSet, items, dsSpec, out)
	}
	if items, err := inv.jobInformer.Lister().List(labels.Everything()); err == nil {
		out = collect(inv, kindJob, items, jobSpec, out)
	}
	if items, err := inv.cronInformer.Lister().List(labels.Everything()); err == nil {
		out = collect(inv, kindCronJob, items, cronSpec, out)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// CountByStatus tallies the current snapshot by status. Statuses absent from
// the snapshot simply read as zero.
func (inv *Inventory) CountByStatus() map[Status]int {
	counts := make(map[Status]int)
	for _, w := range inv.Workloads() {
		counts[w.Status]++
	}
	return counts
}

// PodsSummary scans pods: protected is the count carrying the injected
// volume, total the count considered, drift a reference list of pods lacking
// the volume (capped at maxDriftRefs; the count itself is uncapped and
// visible as total-protected). With enabledOnly, pods outside enabled
// namespaces are ignored entirely.
func (inv *Inventory) PodsSummary(enabledOnly bool) (protected, total int, drift []PodRef) {
	pods, err := inv.podInformer.Lister().List(labels.Everything())
	if err != nil {
		return 0, 0, nil
	}
	drift = make([]PodRef, 0)
	for _, p := range pods {
		if enabledOnly {
			nsObj, err := inv.nsInformer.Lister().Get(p.Namespace)
			if err != nil || !nsconfig.SettingsFrom(nsObj).Enabled {
				continue // namespace unknown or disabled
			}
		}
		total++
		if hasCAVolume(&p.Spec, inv.bundleCM) {
			protected++
			continue
		}
		if len(drift) < maxDriftRefs {
			drift = append(drift, PodRef{Kind: kindPod, Name: p.Name, Namespace: p.Namespace})
		}
	}
	return protected, total, drift
}
