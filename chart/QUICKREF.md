# Quick Reference Guide

## Installation Commands

### Basic Installation
```bash
helm install kubetrust ./chart -n kubetrust-system --create-namespace
```

### With Custom Image
```bash
helm install kubetrust ./chart \
  -n kubetrust-system --create-namespace \
  --set webhook.image.repository=myregistry.com/webhook \
  --set webhook.image.tag=v1.0.0
```

### With Custom Values File
```bash
helm install kubetrust ./chart \
  -n kubetrust-system --create-namespace \
  -f custom-values.yaml
```

## Common Operations

### Label Namespace for Mutation
```bash
kubectl label namespace <namespace-name> kubetrust=enabled
```

### Unlabel Namespace
```bash
kubectl label namespace <namespace-name> kubetrust-
```

### Check Webhook Status
```bash
kubectl get pods -n kubetrust-system
kubectl logs -n kubetrust-system -l app=kubetrust
```

### View Webhook Configuration
```bash
kubectl get mutatingwebhookconfiguration kubetrust -o yaml
```

### Test Pod Mutation
```bash
kubectl run test-pod --image=nginx -n <labeled-namespace>
kubectl get pod test-pod -o yaml | grep -A 10 volumeMounts
```

### Upgrade Release
```bash
helm upgrade kubetrust ./chart -n kubetrust-system -f values.yaml
```

### Uninstall
```bash
helm uninstall kubetrust -n kubetrust-system
```

## Environment Variables (Auto-configured by Helm)

| Variable | Purpose | Default |
|----------|---------|---------|
| TLS_CERT_FILE | Webhook TLS certificate path | /etc/webhook/certs/tls.crt |
| TLS_KEY_FILE | Webhook TLS key path | /etc/webhook/certs/tls.key |
| CA_CONFIGMAP_NAME | ConfigMap with CAs to inject | trust-bundle |
| CA_CONFIGMAP_KEY | Key in ConfigMap | trust-bundle.pem |
| CA_CERT_FILENAME | Filename when mounted in pods | ca-certificates.crt |

## Key Files

- `values.yaml` - Default configuration
- `values-dev.yaml` - Development example
- `values-production.yaml` - Production example
- `DEPLOYMENT.md` - Detailed deployment guide
- `README.md` - Chart documentation

## Mounted Paths in Mutated Pods

The webhook automatically mounts CA certificates to:
- `/etc/ssl/certs/ca-certificates.crt` (standard location)
- `/var/lib/ca-certificates/ca-bundle.pem` (SUSE compatibility)

## Troubleshooting Quick Checks

```bash
# 1. Check webhook pod
kubectl get pods -n kubetrust-system

# 2. Check webhook logs
kubectl logs -n kubetrust-system -l app=kubetrust

# 3. Check certificate secret
kubectl get secret -n kubetrust-system

# 4. Check webhook configuration
kubectl get mutatingwebhookconfiguration

# 5. Check namespace labels
kubectl get namespaces --show-labels

# 6. Test webhook endpoint
kubectl run test-curl --image=curlimages/curl -it --rm -- \
  curl -k https://kubetrust.kubetrust-system.svc:443/
```
