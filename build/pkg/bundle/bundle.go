// Package bundle reads the trust-bundle ConfigMap and parses its PEM content
// into inspectable certificates (spec §9).
package bundle

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

type CertInfo struct {
	Subject        string    `json:"subject"`
	Issuer         string    `json:"issuer"`
	NotBefore      time.Time `json:"notBefore"`
	NotAfter       time.Time `json:"notAfter"`
	Fingerprint    string    `json:"fingerprint"` // sha256 hex, first 16 chars for display
	Expired        bool      `json:"expired"`
	DaysToExpiry   int       `json:"daysToExpiry"`
	ExpirySeverity string    `json:"expirySeverity"` // "ok" | "warning" (<30d) | "critical" (<7d or expired)
}

type BundleInfo struct {
	ConfigMapName   string     `json:"configMapName"`
	ConfigMapKey    string     `json:"configMapKey"`
	Namespace       string     `json:"namespace"`
	ResourceVersion string     `json:"resourceVersion"`
	CertCount       int        `json:"certCount"`
	Certs           []CertInfo `json:"certs"`
	Warnings        []string   `json:"warnings,omitempty"`
	Raw             string     `json:"raw"`
}

type Reader struct {
	client    kubernetes.Interface
	namespace string
	name      string
	key       string
}

func NewReader(client kubernetes.Interface, namespace, name, key string) *Reader {
	return &Reader{client: client, namespace: namespace, name: name, key: key}
}

func (r *Reader) Read(ctx context.Context) (*BundleInfo, error) {
	cm, err := r.getConfigMap(ctx)
	if err != nil {
		return nil, err
	}

	info := &BundleInfo{
		ConfigMapName:   r.name,
		ConfigMapKey:    r.key,
		Namespace:       cm.Namespace,
		ResourceVersion: cm.ResourceVersion,
		Certs:           []CertInfo{}, // empty bundle serializes [] not null
	}
	raw := cm.Data[r.key]
	info.Raw = raw
	rest := []byte(raw)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			if len(rest) > 0 {
				info.Warnings = append(info.Warnings,
					fmt.Sprintf("%d trailing bytes are not PEM blocks", len(rest)))
			}
			break
		}
		if block.Type != "CERTIFICATE" {
			info.Warnings = append(info.Warnings, fmt.Sprintf("skipping PEM block of type %q", block.Type))
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			info.Warnings = append(info.Warnings, fmt.Sprintf("unparseable certificate: %v", err))
			continue
		}
		info.Certs = append(info.Certs, certInfo(cert))
	}
	info.CertCount = len(info.Certs)
	return info, nil
}

// getConfigMap returns the bundle ConfigMap. The configured namespace is only
// a preference: trust-manager syncs the bundle ConfigMap into every namespace
// the Bundle CRD's namespaceSelector matches (enabled namespaces carry the
// trust: enabled label), so on a standard install a healthy bundle commonly
// lives in an application namespace rather than the configured one. On a miss
// here — or when no namespace is configured — the reader lists ConfigMaps by
// name across all namespaces (RBAC already grants cluster-wide configmap
// get/list/watch) and uses the first hit; BundleInfo.Namespace records where
// it was found. A miss in the configured namespace stays preferred-less: the
// configured hit always wins when both exist. NotFound everywhere is the one
// expected error (pre-provision) and surfaces as an apierrors NotFound so the
// dashboard handler maps it to 404.
func (r *Reader) getConfigMap(ctx context.Context) (*corev1.ConfigMap, error) {
	if r.namespace != "" {
		cm, err := r.client.CoreV1().ConfigMaps(r.namespace).Get(ctx, r.name, metav1.GetOptions{})
		if err == nil {
			return cm, nil
		}
		if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("reading bundle configmap %s/%s: %w", r.namespace, r.name, err)
		}
	}
	list, err := r.client.CoreV1().ConfigMaps("").List(ctx, metav1.ListOptions{
		FieldSelector: "metadata.name=" + r.name,
	})
	if err != nil {
		return nil, fmt.Errorf("listing bundle configmaps named %s across namespaces: %w", r.name, err)
	}
	for i := range list.Items {
		// The field selector narrows server-side; match by name client-side
		// too so the fallback stays correct against servers that ignore field
		// selectors (the client-go fake does).
		if list.Items[i].Name == r.name {
			return &list.Items[i], nil
		}
	}
	return nil, fmt.Errorf("reading bundle configmap %s/%s: %w", r.namespace, r.name,
		apierrors.NewNotFound(corev1.Resource("configmaps"), r.name))
}

func certInfo(c *x509.Certificate) CertInfo {
	sum := sha256.Sum256(c.Raw)
	fp := fmt.Sprintf("%x", sum)
	days := int(time.Until(c.NotAfter).Hours() / 24)
	severity := "ok"
	switch {
	case days < 7 || time.Now().After(c.NotAfter):
		severity = "critical"
	case days < 30:
		severity = "warning"
	}
	return CertInfo{
		Subject:        c.Subject.CommonName,
		Issuer:         c.Issuer.CommonName,
		NotBefore:      c.NotBefore,
		NotAfter:       c.NotAfter,
		Fingerprint:    fp[:16],
		Expired:        time.Now().After(c.NotAfter),
		DaysToExpiry:   days,
		ExpirySeverity: severity,
	}
}
