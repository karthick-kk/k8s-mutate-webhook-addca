# Migration Guide

This guide helps you migrate from the legacy manual deployment to the Helm-based deployment.

## Overview of Changes

### Before (Manual Deployment)
- SSL certificates hardcoded in Docker image
- Manual certificate generation with ssl.sh script
- ConfigMap names hardcoded in application code
- Manual YAML file application
- No easy configuration updates

### After (Helm Deployment)
- SSL certificates mounted at runtime from Kubernetes secrets
- Automatic certificate generation via Helm hooks
- Configurable ConfigMap names via environment variables
- Declarative configuration via values.yaml
- Easy upgrades and rollbacks

## Migration Steps

> In the commands below, `<legacy-name>` stands for the name of your legacy
> (pre-Helm) webhook deployment, service and MutatingWebhookConfiguration, and
> `<legacy-label>` for the pod label of that old deployment — substitute the
> actual names and labels from your cluster.

### Step 1: Backup Current Configuration

```bash
# Export current webhook configuration
kubectl get mutatingwebhookconfiguration <legacy-name> -o yaml > backup-webhook-config.yaml

# Export current deployment
kubectl get deployment <legacy-name> -n default -o yaml > backup-deployment.yaml

# Export current service
kubectl get service <legacy-name> -n default -o yaml > backup-service.yaml

# List labeled namespaces
kubectl get namespaces -l kubetrust=enabled
```

### Step 2: Extract Current Certificates (Optional)

If you want to reuse existing certificates:

```bash
# Get current certificates from the running pod
kubectl exec -it <kubetrust-pod> -- cat /app/ssl/kubetrust.pem > current-cert.pem
kubectl exec -it <kubetrust-pod> -- cat /app/ssl/kubetrust.key > current-key.key

# Or from the webhook configuration
kubectl get mutatingwebhookconfiguration <legacy-name> -o jsonpath='{.webhooks[0].clientConfig.caBundle}' | base64 -d > current-ca.pem
```

### Step 3: Remove Old Deployment

```bash
# Delete old resources
kubectl delete mutatingwebhookconfiguration <legacy-name>
kubectl delete deployment <legacy-name> -n default
kubectl delete service <legacy-name> -n default

# Keep namespace labels - they will work with the new deployment
```

### Step 4: Prepare Helm Values

Create a `migration-values.yaml` file:

```yaml
webhook:
  image:
    # Use your existing image or rebuild with the updated code
    repository: mutest-registry:30500/mutateca
    tag: latest
    pullPolicy: Always
  
  # If you want to reuse existing certificates, create a secret first:
  # kubectl create secret tls webhook-tls \
  #   --cert=current-cert.pem --key=current-key.key -n kubetrust-system
  tls:
    existingSecret: ""  # Leave empty to auto-generate
    # OR specify existing secret:
    # existingSecret: "webhook-tls"
  
  # Keep same ConfigMap name if you have existing trust-manager setup
  caInjection:
    configMapName: "trust-bundle"
    configMapKey: "trust-bundle.pem"
    certFileName: "ca-certificates.crt"
  
  # Keep same namespace selector
  namespaceSelector:
    matchLabels:
      kubetrust: enabled

# If you have custom CA certificates
customCA:
  pem: ""  # Add your CA content if needed

# Enable auto certificate generation
certGenerator:
  enabled: true

# Enable trust-manager
trust-manager:
  enabled: true
```

### Step 5: Rebuild and Push Updated Image

The application code has been updated to support runtime configuration:

```bash
cd build

# Build the updated application
make app

# Build and push Docker image
docker build -t mutest-registry:30500/mutateca:v2.0.0 .
docker push mutest-registry:30500/mutateca:v2.0.0
```

Update your values file:
```yaml
webhook:
  image:
    repository: mutest-registry:30500/mutateca
    tag: v2.0.0
```

### Step 6: Install Helm Chart

```bash
helm install kubetrust ./chart \
  -n kubetrust-system --create-namespace \
  -f migration-values.yaml
```

### Step 7: Verify Migration

```bash
# Check webhook is running
kubectl get pods -n kubetrust-system
kubectl logs -n kubetrust-system -l app=kubetrust

# Check webhook configuration
kubectl get mutatingwebhookconfiguration

# Check service
kubectl get svc -n kubetrust-system

# Verify namespace labels are still present
kubectl get namespaces -l kubetrust=enabled --show-labels
```

### Step 8: Test with a New Pod

```bash
# Deploy test pod in a labeled namespace
kubectl run migration-test --image=nginx -n <labeled-namespace>

# Check if CA certificates are mounted
kubectl get pod migration-test -o yaml | grep -A 10 volumeMounts

# Verify the certificates are accessible
kubectl exec migration-test -- ls -la /etc/ssl/certs/
kubectl exec migration-test -- cat /etc/ssl/certs/ca-certificates.crt
```

## Configuration Migration Matrix

| Old Configuration | New Configuration | How to Migrate |
|-------------------|-------------------|----------------|
| Hardcoded cert in image | Runtime secret mount | Use `certGenerator.enabled=true` or provide `webhook.tls.existingSecret` |
| ssl.sh script | Helm hooks | Automatic via `certGenerator` |
| Hardcoded `trust-bundle` | Configurable via env | Set `webhook.caInjection.configMapName` |
| Manual YAML apply | Helm install | Use `helm install` with values file |
| Image rebuild for config changes | Values update | Use `helm upgrade` with new values |

## Rollback Plan

If you need to rollback to the old deployment:

```bash
# Uninstall Helm release
helm uninstall kubetrust -n kubetrust-system

# Restore old deployment
kubectl apply -f backup-deployment.yaml
kubectl apply -f backup-service.yaml
kubectl apply -f backup-webhook-config.yaml

# Verify old deployment is working
kubectl get pods -n default
kubectl logs -n default -l app=<legacy-label>
```

## Compatibility Notes

### Backward Compatibility

The updated application maintains backward compatibility:

1. **Default paths**: If environment variables are not set, uses original paths (`./ssl/kubetrust.pem`, `./ssl/kubetrust.key`)
2. **Default ConfigMap**: Defaults to `trust-bundle` if `CA_CONFIGMAP_NAME` not set
3. **Mutation logic**: Pod mutation behavior unchanged
4. **Namespace selector**: Label changed to `kubetrust=enabled`

### What Changed

1. **Application code**: Added environment variable support
2. **Deployment method**: Manual YAML → Helm chart
3. **Certificate management**: Build-time → Runtime
4. **Configuration**: Hardcoded → Environment variables

### What Stayed the Same

1. **Mutation behavior**: Identical volume mounts and patches
2. **ConfigMap structure**: Same format and keys
3. **Namespace label concept**: Still use labels to select namespaces (now `kubetrust=enabled`)
4. **API**: Same `/mutate` endpoint

## Troubleshooting Migration Issues

### Issue: Old webhook still processing requests

**Cause**: Old mutatingwebhookconfiguration not deleted

**Solution**:
```bash
kubectl delete mutatingwebhookconfiguration <legacy-name>
helm upgrade kubetrust ./chart -n kubetrust-system
```

### Issue: Certificates not working

**Cause**: Certificate validation errors

**Solution**:
```bash
# Check certificate in secret
kubectl get secret kubetrust-webhook-tls -n kubetrust-system -o yaml

# Verify certificate validity
kubectl get secret kubetrust-webhook-tls -n kubetrust-system -o json | \
  jq -r '.data."tls.crt"' | base64 -d | openssl x509 -text -noout

# Regenerate if needed
kubectl delete secret kubetrust-webhook-tls -n kubetrust-system
helm upgrade kubetrust ./helm-chart -n kubetrust-system --reuse-values
```

### Issue: Pods not being mutated after migration

**Cause**: Namespace labels lost or webhook not running

**Solution**:
```bash
# Re-label namespaces
kubectl label namespace <name> kubetrust=enabled

# Check webhook is running
kubectl get pods -n kubetrust-system
kubectl logs -n kubetrust-system -l app=kubetrust

# Check webhook configuration
kubectl get mutatingwebhookconfiguration kubetrust -o yaml
```

### Issue: Different ConfigMap name needed

**Cause**: Using different trust-manager configuration

**Solution**:
```bash
helm upgrade kubetrust ./chart \
  -n kubetrust-system \
  --set webhook.caInjection.configMapName=your-configmap-name \
  --set webhook.caInjection.configMapKey=your-key
```

## Post-Migration Optimization

### 1. Update to Replicated Deployment

```yaml
webhook:
  replicas: 2  # or more for high availability
```

### 2. Configure Resource Limits

```yaml
webhook:
  resources:
    limits:
      cpu: 1000m
      memory: 256Mi
    requests:
      cpu: 500m
      memory: 128Mi
```

### 3. Use Private Registry

```yaml
webhook:
  image:
    repository: your-private-registry.com/kubetrust/webhook
    pullPolicy: IfNotPresent
```

### 4. Implement Monitoring

Add monitoring labels and annotations:

```yaml
commonLabels:
  monitoring: enabled

commonAnnotations:
  prometheus.io/scrape: "true"
```

## Support

For migration assistance:
- Check DEPLOYMENT.md for detailed deployment instructions
- Review QUICKREF.md for common operations
- Open an issue on GitHub for migration-specific problems
