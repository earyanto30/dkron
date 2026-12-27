#!/bin/bash
# Creates what Dkron nodes need to trust each other:
#   certs/ca.key          signs the certificates. Keep it private, nodes don't need it
#   certs/<node>/         CA, certificate and key of each node
#   DKRON_ENCRYPT in .env shared key to join the cluster
# Run it again to renew the certificates, then restart all the nodes. The CA and the
# shared key are kept.
#
# Usage: scripts/setup-node-security.sh [node...]   (default: server agent)
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077

DAYS=825
CERTS=${CERTS_DIR:-certs}
ENV_FILE=${ENV_FILE:-.env}
mkdir -p "$CERTS"
# The compose file mounts it. Docker would create it as root, see setup-kubernetes.sh
mkdir -p kube

if [ ! -f "$CERTS/ca.key" ]; then
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 3650 \
    -subj "/CN=Dkron CA" -keyout "$CERTS/ca.key" -out "$CERTS/ca.crt" 2>/dev/null
  echo "Created the CA in $CERTS"
fi

[ $# -gt 0 ] || set -- server agent
for node in "$@"; do
  dir="$CERTS/$node"
  mkdir -p "$dir"
  openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -subj "/CN=$node" -keyout "$dir/node.key.new" -out "$dir/node.csr" 2>/dev/null
  # Nodes verify that the certificate is valid for the name "dkron"
  openssl x509 -req -in "$dir/node.csr" -CA "$CERTS/ca.crt" -CAkey "$CERTS/ca.key" -CAcreateserial -days "$DAYS" \
    -extfile <(printf 'subjectAltName=DNS:dkron\nextendedKeyUsage=serverAuth,clientAuth\n') -out "$dir/node.crt.new" 2>/dev/null
  cp "$CERTS/ca.crt" "$dir/ca.crt"
  mv "$dir/node.key.new" "$dir/node.key"
  mv "$dir/node.crt.new" "$dir/node.crt"
  rm "$dir/node.csr"
  echo "Created the certificate of $node, $(openssl x509 -in "$dir/node.crt" -noout -enddate)"
done

if ! grep -qs '^DKRON_ENCRYPT=' "$ENV_FILE"; then
  # Don't join the last line if it has no end
  [ ! -s "$ENV_FILE" ] || [ -z "$(tail -c1 "$ENV_FILE")" ] || echo >> "$ENV_FILE"
  echo "DKRON_ENCRYPT=$(openssl rand -base64 32)" >> "$ENV_FILE"
  echo "Added DKRON_ENCRYPT to $ENV_FILE"
fi
