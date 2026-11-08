
## Gitea Install

helm repo add gitea-charts https://dl.gitea.com/charts/
helm repo update
helm install gitea gitea-charts/gitea -n gitea --create-namespace
kubectl create secret tls gitea-tls --cert=ssl/gitea.company.pem --key=ssl/gitea.company-key.pem -n gitea

```bash
kubectl apply -n gitea -f - <<EOF
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata:
  name: gitea
spec:
  entryPoints:
    - websecure
  routes:
    - match: Host(\`gitea.company\`)
      kind: Rule
      services:
        - name: gitea-http
          port: 3000
  tls:
    secretName: gitea-tls
EOF
```

##  Authentik install
helm repo add goauthentik https://charts.goauthentik.io/
helm install authentik -n authentik --create-namespace goauthentik/authentik --set authentik.secret_key=mySecretk3y --set postgresql.enabled=true --set postgresql.auth.password=secret123 --set authentik.postgresql.password=secret123 --set redis.enabled=true
kubectl create secret tls authentik-tls --cert=ssl/authentik.company.pem --key=ssl/authentik.company-key.pem -n authentik

```bash
kubectl apply -n authentik -f - <<EOF
apiVersion: traefik.io/v1alpha1
kind: IngressRoute
metadata:
  name: authentik
spec:
  entryPoints:
    - websecure
  routes:
    - match: Host(\`authentik.company\`)
      kind: Rule
      services:
        - name: authentik-server
          port: 80
  tls:
    secretName: authentik-tls
EOF
```

