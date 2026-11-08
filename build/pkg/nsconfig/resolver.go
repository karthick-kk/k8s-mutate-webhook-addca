package nsconfig

import (
	"context"
	"fmt"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Resolver resolves namespace settings. Implementations must be safe for
// concurrent use. An error means "could not determine" — callers fail open.
type Resolver interface {
	Settings(ctx context.Context, namespace string) (Settings, error)
}

type cacheEntry struct {
	settings Settings
	expires  time.Time
}

// ClientResolver reads namespaces from the API server with a per-namespace
// TTL cache. Phase 2 replaces this with an informer-backed Resolver sharing
// this interface; the webhook's behavior is identical.
type ClientResolver struct {
	client kubernetes.Interface
	ttl    time.Duration

	mu    sync.Mutex
	cache map[string]cacheEntry
}

func NewClientResolver(client kubernetes.Interface, ttl time.Duration) *ClientResolver {
	return &ClientResolver{client: client, ttl: ttl, cache: map[string]cacheEntry{}}
}

func (r *ClientResolver) Settings(ctx context.Context, namespace string) (Settings, error) {
	if r.ttl > 0 {
		r.mu.Lock()
		if c, ok := r.cache[namespace]; ok && time.Now().Before(c.expires) {
			r.mu.Unlock()
			return c.settings, nil
		}
		r.mu.Unlock()
	}

	ns, err := r.client.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		// Fail-open (spec §6.3): the namespaceSelector already filtered this
		// request to an enabled namespace, so assume defaults apply.
		return Settings{Enabled: true,
			Warnings: []string{fmt.Sprintf("namespace lookup failed, failing open: %v", err)},
		}, nil
	}

	s := SettingsFrom(ns)
	if r.ttl > 0 {
		r.mu.Lock()
		r.cache[namespace] = cacheEntry{settings: s, expires: time.Now().Add(r.ttl)}
		r.mu.Unlock()
	}
	return s, nil
}

// compile-time interface check
var _ Resolver = (*ClientResolver)(nil)
