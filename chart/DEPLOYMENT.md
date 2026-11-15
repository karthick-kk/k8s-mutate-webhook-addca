# Kubetrust Deployment Guide

This guide provides step-by-step instructions for deploying the kubetrust mutating webhook using Helm.

## Table of Contents

1. [Prerequisites](#prerequisites)
2. [Quick Start](#quick-start)
3. [Deployment Scenarios](#deployment-scenarios)
4. [Configuration Options](#configuration-options)
5. [Post-Installation](#post-installation)
6. [Troubleshooting](#troubleshooting)

## Prerequisites

- Kubernetes cluster (1.16+)
- Helm 3.0+
- `kubectl` configured to access your cluster
- Appropriate RBAC permissions to create webhooks, services, and deployments

## Quick Start

### 1. Build and Push the Webhook Image

```bash
cd build
make app
docker build -t your-registry.com/kubetrust/webhook:v1.0.0 .
docker push your-registry.com/kubetrust/webhook:v1.0.0
```

### 2. Install with Auto-Generated Certificates

**trust-manager is automatically installed as a subchart** - no separate installation needed!

```bash
# First, update chart dependencies
cd chart
helm dependency update

# Install kubetrust
helm install kubetrust . \
  --namespace kubetrust-system \
  --create-namespace \
  --set webhook.image.repository=your-registry.com/kubetrust/webhook \
  --set webhook.image.tag=v1.0.0
```

### 3. Label Namespaces for Mutation

```bash
kubectl label namespace default kubetrust=enabled
```

### 4. Test the Webhook

```bash
kubectl run test-nginx --image=nginx -n default
kubectl get pod test-nginx -o yaml | grep -A 10 volumeMounts
```

## Deployment Scenarios

### Scenario 1: Development Environment with Auto-Generated Certificates

This is the simplest setup for testing and development.

```bash
helm install kubetrust ./chart \
  --namespace kubetrust-system \
  --create-namespace \
  -f chart/values-dev.yaml
```

**values-dev.yaml:**
```yaml
webhook:
  image:
    repository: localhost:5000/kubetrust/webhook
    tag: latest
    pullPolicy: Always

certGenerator:
  enabled: true

targetNamespaces:
  - default
```

### Scenario 2: Production with Custom CA Certificates

For production environments where you have existing CA certificates.

**Step 1:** Create a values file with your CA certificate:

```yaml
# production-values.yaml
webhook:
  image:
    repository: your-registry.com/kubetrust/webhook
    tag: v1.0.0
    pullPolicy: IfNotPresent
  
  replicas: 2
  
  resources:
    limits:
      cpu: 1000m
      memory: 256Mi
    requests:
      cpu: 500m
      memory: 128Mi

customCA:
  pem: |
    -----BEGIN CERTIFICATE-----
    MIIDXTCCAkWgAwIBAgIJAKL0UG+mRkmLMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNV
    # ... paste your CA certificate here ...
    -----END CERTIFICATE-----

certGenerator:
  enabled: true

targetNamespaces:
  - production
  - staging
```

**Step 2:** Install:

```bash
helm install kubetrust ./helm-chart \
  --namespace kubetrust-system \
  --create-namespace \
  -f production-values.yaml
```

### Scenario 3: Using Existing Kubernetes Secrets

If you already have certificates in Kubernetes secrets:

**Step 1:** Create the TLS secret:

```bash
kubectl create secret tls webhook-tls \
  --cert=path/to/tls.crt \
  --key=path/to/tls.key \
  -n kubetrust-system
```

**Step 2:** Create values file:

```yaml
# existing-secret-values.yaml
webhook:
  image:
    repository: your-registry.com/kubetrust/webhook
    tag: v1.0.0
  
  tls:
    existingSecret: webhook-tls
    certKey: tls.crt
    keyKey: tls.key

certGenerator:
  enabled: false  # Disable auto-generation

customCA:
  existingSecret: custom-ca-secret
  existingSecretKey: ca.crt
```

**Step 3:** Install:

```bash
helm install kubetrust ./helm-chart \
  --namespace kubetrust-system \
  --create-namespace \
  -f existing-secret-values.yaml
```

### Scenario 4: Custom ConfigMap Configuration

If you want to use a different ConfigMap for CA injection:

```yaml
# custom-configmap-values.yaml
webhook:
  image:
    repository: your-registry.com/kubetrust/webhook
    tag: v1.0.0
  
  caInjection:
    configMapName: my-custom-ca-bundle
    configMapKey: ca-bundle.crt
    certFileName: trusted-ca.crt
```

Install:

```bash
helm install kubetrust ./chart \
  --namespace kubetrust-system \
  --create-namespace \
  -f custom-configmap-values.yaml
```

## Configuration Options

### Environment Variables

The webhook supports these environment variables (set automatically by Helm):

| Variable | Description | Default |
|----------|-------------|---------|
| `TLS_CERT_FILE` | Path to TLS certificate | `/etc/webhook/certs/tls.crt` |
| `TLS_KEY_FILE` | Path to TLS key | `/etc/webhook/certs/tls.key` |
| `CA_CONFIGMAP_NAME` | ConfigMap name for CA injection | `trust-bundle` |
| `CA_CONFIGMAP_KEY` | Key in ConfigMap | `trust-bundle.pem` |
| `CA_CERT_FILENAME` | Filename for mounted cert | `ca-certificates.crt` |

### Helm Values

See [values.yaml](values.yaml) for complete documentation of all available parameters.

Key sections:
- `webhook.*` - Webhook deployment configuration
- `webhook.tls.*` - TLS certificate configuration
- `webhook.caInjection.*` - CA injection settings
- `customCA.*` - Custom CA certificate provision
- `certGenerator.*` - Auto certificate generation
- `trust-manager.*` - Trust-manager subchart

## Post-Installation

### 1. Verify Installation

```bash
# Check webhook pod
kubectl get pods -n kubetrust-system
kubectl logs -n kubetrust-system -l app=kubetrust

# Check webhook configuration
kubectl get mutatingwebhookconfiguration

# Check service
kubectl get svc -n kubetrust-system
```

### 2. Label Namespaces

```bash
# Label individual namespaces
kubectl label namespace production kubetrust=enabled
kubectl label namespace staging kubetrust=enabled

# Or specify in values.yaml
targetNamespaces:
  - production
  - staging
```

### 3. Test Pod Mutation

Deploy a test pod:

```bash
kubectl run test-pod --image=nginx -n production
```

Verify CA certificates are mounted:

```bash
kubectl get pod test-pod -n production -o yaml | grep -A 10 volumeMounts

# You should see:
# - mountPath: /etc/ssl/certs/
#   name: ca-certificates
#   readOnly: true
```

### 4. Verify CA Certificate Contents

```bash
# Check the trust bundle ConfigMap created by trust-manager
kubectl get configmap trust-bundle -n production
kubectl describe configmap trust-bundle -n production

# Verify CA certificates in the pod
kubectl exec test-pod -n production -- ls -la /etc/ssl/certs/
kubectl exec test-pod -n production -- cat /etc/ssl/certs/ca-certificates.crt
```

### How It Works

1. **Custom CA Secret**: Your custom CA certificate is stored in a Kubernetes Secret
2. **Bundle CRD**: trust-manager's Bundle CRD combines your custom CA with system CAs
3. **Trust Bundle ConfigMap**: The Bundle creates a ConfigMap (e.g., `trust-bundle`) with the consolidated certificates
4. **Webhook Injection**: The kubetrust webhook automatically mounts this ConfigMap into pods in labeled namespaces

## Upgrading

### Upgrade the Release

```bash
helm upgrade kubetrust ./helm-chart \
  --namespace kubetrust-system \
  -f your-values.yaml
```

### Update Image Version

```bash
helm upgrade kubetrust ./helm-chart \
  --namespace kubetrust-system \
  --set webhook.image.tag=v1.1.0
```

### Refresh Certificates

If certificates are expiring, recreate them:

```bash
# Delete existing secret
kubectl delete secret kubetrust-webhook-tls -n kubetrust-system

# Upgrade to trigger cert regeneration
helm upgrade kubetrust ./helm-chart \
  --namespace kubetrust-system \
  --reuse-values
```

## Uninstalling

```bash
# Uninstall the chart
helm uninstall kubetrust -n kubetrust-system

# Clean up namespace
kubectl delete namespace kubetrust-system

# Remove labels from namespaces (if needed)
kubectl label namespace default kubetrust-
kubectl label namespace production kubetrust-
```

## Troubleshooting

### Problem: Webhook Pod Not Starting

**Check logs:**
```bash
kubectl logs -n kubetrust-system -l app=kubetrust
```

**Common causes:**
- TLS certificates not found
- Invalid certificate format
- Image pull errors

**Solution:**
```bash
# Check certificate secret
kubectl get secret -n kubetrust-system
kubectl describe secret kubetrust-webhook-tls -n kubetrust-system

# Check cert generation job
kubectl get jobs -n kubetrust-system
kubectl logs -n kubetrust-system job/kubetrust-certgen-create
```

### Problem: Pods Not Being Mutated

**Check namespace labels:**
```bash
kubectl get namespace <name> --show-labels
```

**Verify webhook configuration:**
```bash
kubectl get mutatingwebhookconfiguration kubetrust -o yaml
```

**Check webhook service:**
```bash
kubectl get svc -n kubetrust-system
kubectl get endpoints -n kubetrust-system
```

**Test webhook connectivity:**
```bash
kubectl run test-curl --image=curlimages/curl -it --rm -- \
  curl -k https://kubetrust.kubetrust-system.svc.cluster.local:443/
```

### Problem: Certificate Errors

**Symptom:** Webhook returns certificate errors

**Check certificate validity:**
```bash
kubectl get secret kubetrust-webhook-tls -n kubetrust-system -o json | \
  jq -r '.data."tls.crt"' | base64 -d | openssl x509 -text -noout
```

**Regenerate certificates:**
```bash
kubectl delete secret kubetrust-webhook-tls -n kubetrust-system
helm upgrade kubetrust ./helm-chart -n kubetrust-system --reuse-values
```

### Problem: ConfigMap Not Found

**Symptom:** Pods fail to start after mutation

**Check trust bundle ConfigMap:**
```bash
# The ConfigMap is created by trust-manager's Bundle CRD
kubectl get configmap trust-bundle -n <namespace>
kubectl describe configmap trust-bundle -n <namespace>

# Check the Bundle CRD resource
kubectl get bundle trust-bundle
kubectl describe bundle trust-bundle
```

**Verify trust-manager is running:**
```bash
# trust-manager is installed in the same namespace as kubetrust
kubectl get pods -n kubetrust-system | grep trust-manager
kubectl logs -n kubetrust-system -l app.kubernetes.io/name=trust-manager
```

### Enable Debug Logging

To see detailed webhook logs, check the pod logs:

```bash
kubectl logs -n kubetrust-system -l app=kubetrust -f
```

The webhook logs will show:
- Received requests
- Configuration being used
- Patches being applied

## Advanced Topics

### Using with cert-manager

You can use cert-manager instead of the built-in certificate generator:

```yaml
webhook:
  tls:
    existingSecret: webhook-cert

certGenerator:
  enabled: false
```

Then create a Certificate resource:

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: webhook-cert
  namespace: kubetrust-system
spec:
  secretName: webhook-cert
  dnsNames:
  - kubetrust.kubetrust-system.svc
  - kubetrust.kubetrust-system.svc.cluster.local
  issuerRef:
    name: selfsigned-issuer
    kind: Issuer
```

### Integration with trust-manager

The chart includes trust-manager as a subchart. Configure trust-manager to consolidate multiple CA sources:

```yaml
trust-manager:
  enabled: true
  app:
    trust:
      namespace: kubetrust-system
```

## Support

For issues and questions:
- GitHub Issues: https://github.com/karthick-kk/kubetrust/issues
- Documentation: https://github.com/karthick-kk/kubetrust
