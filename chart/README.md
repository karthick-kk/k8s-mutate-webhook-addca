# kubetrust Helm Chart

Kubernetes mutating webhook for automatic CA certificate injection into pods.

## Introduction

This chart deploys a mutating admission webhook that automatically injects CA certificate trust bundle into pods running in labeled namespaces. It uses trust-manager's Bundle CRD to combine custom CA certificates with system CA certificates into a unified trust bundle ConfigMap, which is then mounted into pods.

**trust-manager is included as a subchart** and will be automatically installed with kubetrust unless disabled.

## Prerequisites

- Kubernetes 1.16+
- Helm 3.0+
- cert-manager is **NOT required** - trust-manager can run standalone

## Installing the Chart

```bash
# First, update chart dependencies to download trust-manager
cd chart
helm dependency update

# Install with default values
helm install kubetrust . -n kubetrust-system --create-namespace

# Or install with custom values
helm install kubetrust . -n kubetrust-system --create-namespace -f custom-values.yaml
```

**Note**: The `helm dependency update` command downloads the trust-manager chart from the Jetstack repository. This is required before the first installation.

## Configuration

The following table lists the configurable parameters and their default values.

### Webhook Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.image.repository` | Webhook container image repository | `mutest-registry:30500/mutateca` |
| `webhook.image.tag` | Webhook container image tag | `latest` |
| `webhook.image.pullPolicy` | Image pull policy | `Always` |
| `webhook.replicas` | Number of webhook replicas | `1` |
| `webhook.resources.limits.cpu` | CPU limit | `500m` |
| `webhook.resources.limits.memory` | Memory limit | `128Mi` |
| `webhook.resources.requests.cpu` | CPU request | `250m` |
| `webhook.resources.requests.memory` | Memory request | `64Mi` |

### TLS Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.tls.certPEM` | Base64 encoded TLS certificate (if not using auto-generation) | `""` |
| `webhook.tls.keyPEM` | Base64 encoded TLS key (if not using auto-generation) | `""` |
| `webhook.tls.caPEM` | Base64 encoded CA certificate for webhook | `""` |
| `webhook.tls.existingSecret` | Name of existing secret containing TLS cert/key | `""` |

### CA Injection Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.caInjection.configMapName` | ConfigMap name containing CA certificates | `trust-bundle` |
| `webhook.caInjection.configMapKey` | Key in ConfigMap | `trust-bundle.pem` |
| `webhook.caInjection.certFileName` | Filename for mounted certificate | `ca-certificates.crt` |

### Custom CA Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `customCA.pem` | Custom CA certificate content (PEM format) | `""` |
| `customCA.existingSecret` | Existing secret containing CA certificate | `""` |
| `customCA.existingSecretKey` | Key in existing secret | `ca.crt` |

### Certificate Generator

| Parameter | Description | Default |
|-----------|-------------|---------|
| `certGenerator.enabled` | Enable automatic certificate generation | `true` |
| `certGenerator.image.repository` | Certificate generator image | `registry.k8s.io/ingress-nginx/kube-webhook-certgen` |
| `certGenerator.image.tag` | Certificate generator image tag | `v1.4.0` |

### Trust Manager

| Parameter | Description | Default |
|-----------|-------------|---------|
| `trust-manager.enabled` | Enable trust-manager subchart (automatically installed) | `true` |

**Note**: trust-manager is included as a dependency and will be installed automatically. You can configure trust-manager by adding values under the `trust-manager` key. See the [trust-manager documentation](https://github.com/cert-manager/trust-manager) for available options.

### Target Namespaces

| Parameter | Description | Default |
|-----------|-------------|---------|
| `targetNamespaces` | Array of namespace names to label for mutation | `[]` |

## Usage Examples

### Example 1: Basic Installation with Auto-Generated Certificates

```bash
helm install kubetrust ./helm-chart -n kubetrust-system --create-namespace
```

### Example 2: Installing with Custom CA Certificate

Create a `values.yaml` file:

```yaml
customCA:
  pem: |
    -----BEGIN CERTIFICATE-----
    MIIDXTCCAkWgAwIBAgIJAKL0UG+mRkmLMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNV
    ...
    -----END CERTIFICATE-----

targetNamespaces:
  - default
  - production
```

Install:

```bash
helm install kubetrust ./helm-chart -n kubetrust-system --create-namespace -f values.yaml
```

### Example 3: Using Custom Image Registry

```yaml
webhook:
  image:
    repository: my-registry.com/kubetrust/webhook
    tag: v1.0.0
    pullPolicy: IfNotPresent
```

### Example 4: Providing Your Own TLS Certificates

```yaml
webhook:
  tls:
    certPEM: |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----
    keyPEM: |
      -----BEGIN PRIVATE KEY-----
      ...
      -----END PRIVATE KEY-----
    caPEM: |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----

certGenerator:
  enabled: false
```

### Example 5: Using Different ConfigMap for CA Injection

```yaml
webhook:
  caInjection:
    configMapName: my-custom-ca-bundle
    configMapKey: ca-bundle.crt
    certFileName: trusted-ca.crt
```

## Labeling Namespaces for Mutation

For the webhook to mutate pods in a namespace, the namespace must be labeled:

```bash
kubectl label namespace default kubetrust=enabled
kubectl label namespace production kubetrust=enabled
```

Or use the `targetNamespaces` value to automatically create and label namespaces during installation.

## Verifying the Installation

1. Check that the webhook pod is running:
```bash
kubectl get pods -n kubetrust-system
```

2. Check the webhook configuration:
```bash
kubectl get mutatingwebhookconfiguration
```

3. Deploy a test pod in a labeled namespace:
```bash
kubectl label namespace default kubetrust=enabled
kubectl run test-pod --image=nginx -n default
kubectl get pod test-pod -n default -o yaml | grep -A 5 volumeMounts
```

You should see the CA certificate volume mounted at `/etc/ssl/certs/`.

## Uninstalling the Chart

```bash
helm uninstall kubetrust -n kubetrust-system
```

## Troubleshooting

### Webhook Pod Not Starting

Check the pod logs:
```bash
kubectl logs -n kubetrust-system -l app=mutateme
```

### Certificates Not Auto-Generated

Check the cert generation job:
```bash
kubectl get jobs -n kubetrust-system
kubectl logs -n kubetrust-system job/kubetrust-certgen-create
```

### Pods Not Being Mutated

1. Verify namespace is labeled: `kubectl get namespace <name> --show-labels`
2. Check webhook configuration: `kubectl get mutatingwebhookconfiguration -o yaml`
3. Check webhook service: `kubectl get svc -n kubetrust-system`
4. Verify trust bundle ConfigMap exists: `kubectl get configmap trust-bundle`
5. Check Bundle CRD status: `kubectl get bundle trust-bundle -o yaml`

## Parameters Reference

For a complete list of parameters, see the [values.yaml](values.yaml) file.
