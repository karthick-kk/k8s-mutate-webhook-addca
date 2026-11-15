package bundle

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// selfCert returns a PEM block for a self-signed cert expiring in days.
func selfCert(t *testing.T, cn string, days int) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Duration(days) * 24 * time.Hour),
		IsCA:         true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func cmFixture(pems ...[]byte) *corev1.ConfigMap {
	raw := ""
	for _, p := range pems {
		raw += string(p)
	}
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "trust-bundle", Namespace: "kubetrust-system", ResourceVersion: "42"},
		Data:       map[string]string{"trust-bundle.pem": raw},
	}
}

func TestReadParsesCerts(t *testing.T) {
	cl := fake.NewSimpleClientset(cmFixture(
		selfCert(t, "system-ca", 365),
		selfCert(t, "aging-ca", 20),
		selfCert(t, "dying-ca", 3),
	))
	r := NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	info, err := r.Read(t.Context())
	require.NoError(t, err)
	require.Len(t, info.Certs, 3)
	assert.Equal(t, 3, info.CertCount)
	assert.Equal(t, "ok", info.Certs[0].ExpirySeverity)
	assert.Equal(t, "warning", info.Certs[1].ExpirySeverity)
	assert.Equal(t, "critical", info.Certs[2].ExpirySeverity)
	assert.Equal(t, "system-ca", info.Certs[0].Subject, "subject CN surfaces")
	assert.Equal(t, "42", info.ResourceVersion)
	assert.Contains(t, info.Raw, "BEGIN CERTIFICATE")
}

func TestReadGarbagePEMBlockWarns(t *testing.T) {
	cl := fake.NewSimpleClientset(cmFixture([]byte("not a pem block at all")))
	r := NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	info, err := r.Read(t.Context())
	require.NoError(t, err, "unparseable bundle content is a warning, not an error (inspection fail-open)")
	assert.Equal(t, 0, info.CertCount)
	assert.NotEmpty(t, info.Warnings)
}

func TestReadEmptyBundle(t *testing.T) {
	cl := fake.NewSimpleClientset(cmFixture())
	r := NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	info, err := r.Read(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 0, info.CertCount)
	// An empty bundle must serialize "certs": [], not null (API consumers).
	raw, err := json.Marshal(info)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"certs":[]`)
}

func TestReadNotFound(t *testing.T) {
	cl := fake.NewSimpleClientset()
	r := NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	_, err := r.Read(t.Context())
	assert.Error(t, err, "missing ConfigMap is a real error (handler maps to 404)")
	assert.True(t, apierrors.IsNotFound(err),
		"handler maps the miss via apierrors.IsNotFound → 404")
}

// Live phase-3 QA scenario: trust-manager syncs the bundle ConfigMap into
// every namespace the Bundle CRD's namespaceSelector matches (enabled
// namespaces carry trust: enabled) — so on a standard install the bundle
// lives in `default` while the reader is configured for the release
// namespace. A miss in the configured namespace must fall back to a
// cluster-wide by-name list instead of 404ing a healthy bundle.
func TestReadFallsBackToSyncedNamespace(t *testing.T) {
	cm := cmFixture(selfCert(t, "system-ca", 365))
	cm.Namespace = "default"
	cl := fake.NewSimpleClientset(cm)
	r := NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	info, err := r.Read(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "default", info.Namespace, "BundleInfo.Namespace reports the hit's namespace")
	require.Len(t, info.Certs, 1)
	assert.Equal(t, "system-ca", info.Certs[0].Subject)
}

func TestReadPrefersConfiguredNamespace(t *testing.T) {
	here := cmFixture(selfCert(t, "here-ca", 365)) // kubetrust-system
	there := cmFixture(selfCert(t, "there-ca", 365))
	there.Namespace = "default"
	cl := fake.NewSimpleClientset(here, there)
	r := NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	info, err := r.Read(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "kubetrust-system", info.Namespace, "the configured namespace stays the deterministic preference")
	require.Len(t, info.Certs, 1)
	assert.Equal(t, "here-ca", info.Certs[0].Subject)
}

func TestReadUnsetNamespaceListsClusterWide(t *testing.T) {
	cm := cmFixture(selfCert(t, "system-ca", 365))
	cm.Namespace = "default"
	cl := fake.NewSimpleClientset(cm)
	r := NewReader(cl, "", "trust-bundle", "trust-bundle.pem")
	info, err := r.Read(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "default", info.Namespace)
}

// A name lookalike elsewhere (kube-root-ca.crt is in every namespace) must
// not satisfy the reader: the fallback matches by name, not by existence.
func TestReadNotFoundIgnoresForeignConfigMaps(t *testing.T) {
	other := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "kube-root-ca.crt", Namespace: "default"},
		Data:       map[string]string{"ca.crt": "not the bundle"},
	}
	cl := fake.NewSimpleClientset(other)
	r := NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	_, err := r.Read(t.Context())
	assert.Error(t, err)
	assert.True(t, apierrors.IsNotFound(err),
		"missing everywhere stays a NotFound (handler → 404)")
}
