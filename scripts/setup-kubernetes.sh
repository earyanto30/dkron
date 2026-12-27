#!/bin/bash
# Creates an account for the kubernetes executor, and saves it in kube/config. It can only
# manage Jobs and read their output in one namespace. Needs kubectl with an admin account.
#
#   KUBE_CONTEXT    context of kubectl            (default: the current one)
#   KUBE_NAMESPACE  namespace of the jobs         (default: dkron)
#   KUBE_SERVER     address of the cluster for Dkron, if it's not the one of kubectl
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077

NAMESPACE=${KUBE_NAMESPACE:-dkron}
OUT=${KUBE_OUT:-kube/config}
CONTEXT=${KUBE_CONTEXT:-$(kubectl config current-context)}
kube() { kubectl --context "$CONTEXT" "$@"; }

SERVER=${KUBE_SERVER:-$(kube config view --minify -o jsonpath='{.clusters[0].cluster.server}')}
echo "Cluster: $CONTEXT ($SERVER), namespace: $NAMESPACE"
if [ -t 0 ]; then
  read -rp "Create the account there? [y/N] " answer
  [ "$answer" = y ] || exit 1
fi

# Existing namespaces keep their labels
kube get namespace "$NAMESPACE" >/dev/null 2>&1 || kube create -f - <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: $NAMESPACE
  labels:
    # Containers can't take control of the nodes
    pod-security.kubernetes.io/enforce: baseline
EOF
kube apply -n "$NAMESPACE" -f - <<EOF
apiVersion: v1
kind: ServiceAccount
metadata:
  name: dkron
---
apiVersion: v1
kind: Secret
metadata:
  name: dkron-token
  annotations:
    kubernetes.io/service-account.name: dkron
type: kubernetes.io/service-account-token
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: dkron
rules:
  - apiGroups: [batch]
    resources: [jobs]
    verbs: [create, get, delete]
  - apiGroups: [""]
    resources: [pods]
    verbs: [list]
  - apiGroups: [""]
    resources: [pods/log]
    verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: dkron
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: dkron
subjects:
  - kind: ServiceAccount
    name: dkron
    namespace: $NAMESPACE
EOF

secret() { kube get secret dkron-token -n "$NAMESPACE" -o jsonpath="{.data.$1}"; }
for _ in $(seq 30); do
  TOKEN=$(secret token | base64 -d)
  [ -z "$TOKEN" ] || break
  sleep 1
done
[ -n "$TOKEN" ] || { echo "The cluster didn't create the token" >&2; exit 1; }

mkdir -p "$(dirname "$OUT")"
cat > "$OUT" <<EOF
apiVersion: v1
kind: Config
current-context: dkron
clusters:
  - name: dkron
    cluster:
      server: $SERVER
      certificate-authority-data: $(secret 'ca\.crt')
users:
  - name: dkron
    user:
      token: $TOKEN
contexts:
  - name: dkron
    context:
      cluster: dkron
      user: dkron
      namespace: $NAMESPACE
EOF
echo "Saved $OUT"
case "$SERVER" in
  *//127.*|*//localhost*|*//0.0.0.0*|*//\[::1\]*)
    echo "Warning: Dkron can't reach $SERVER from its container. Run this again with KUBE_SERVER set to an address it can reach." >&2 ;;
esac
