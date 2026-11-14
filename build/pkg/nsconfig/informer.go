package nsconfig

import (
	"context"
	"fmt"
	"sort"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/tools/cache"
)

// NamespaceEntry is a namespace snapshot with derived settings.
type NamespaceEntry struct {
	Name     string
	Settings Settings
}

// InformerResolver serves Settings from a shared namespace informer cache.
// Safe for concurrent use. Implements Resolver (compile-time check below).
type InformerResolver struct {
	informer coreinformers.NamespaceInformer
}

var _ Resolver = (*InformerResolver)(nil)

// NewInformerResolver registers a namespace informer on the factory. Call
// factory.Start + WaitForCacheSync before serving admission traffic.
func NewInformerResolver(factory informers.SharedInformerFactory) *InformerResolver {
	informer := factory.Core().V1().Namespaces()
	// Eagerly create the shared informer: generated informer accessors are
	// lazy — the factory only learns about this informer on the first
	// Informer() call. Without this, factory.Start finds no informers and
	// WaitForCacheSync blocks forever.
	informer.Informer()
	return &InformerResolver{informer: informer}
}

// Settings resolves namespace settings from the informer cache. Fail-open
// (spec §6.3): a cache miss returns Enabled=true + warning — the API server's
// namespaceSelector already filtered this request to an enabled namespace.
func (r *InformerResolver) Settings(ctx context.Context, namespace string) (Settings, error) {
	ns, err := r.informer.Lister().Get(namespace)
	if err != nil {
		return Settings{Enabled: true,
			Warnings: []string{fmt.Sprintf("namespace %q not in cache, failing open: %v", namespace, err)},
		}, nil
	}
	return SettingsFrom(ns), nil
}

// WaitForCacheSync blocks until the namespace cache syncs (or stop closes).
func (r *InformerResolver) WaitForCacheSync(stopCh <-chan struct{}) bool {
	return cache.WaitForCacheSync(stopCh, r.informer.Informer().HasSynced)
}

// ListNamespaces returns a snapshot of all cached namespaces with derived
// settings, sorted by name.
func (r *InformerResolver) ListNamespaces() []NamespaceEntry {
	items, err := r.informer.Lister().List(labels.Everything())
	if err != nil {
		return nil
	}
	out := make([]NamespaceEntry, 0, len(items))
	for _, ns := range items {
		out = append(out, NamespaceEntry{Name: ns.Name, Settings: SettingsFrom(ns)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
