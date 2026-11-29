#!/usr/bin/env bash
set -euo pipefail

SSH_TARGET="joshuatree"
DEPLOY_DIR="~/att-air-stats"
NAMESPACE="monitoring"
TAG="${1:-$(git rev-parse --short HEAD)}"

echo "=== 1. Pushing linux/amd64 OCI images to GHCR (tag: $TAG) ==="
bazel run //cmd/collector:push -- --tag "$TAG" --tag latest
bazel run //services/web-monitor:push -- --tag "$TAG" --tag latest

echo "=== 2. Syncing Helm chart, dashboards, and host forwarder to $SSH_TARGET ==="
ssh "$SSH_TARGET" "mkdir -p $DEPLOY_DIR/charts/att-air-stats/templates $DEPLOY_DIR/grafana/dashboards $DEPLOY_DIR/thanos"
scp -r charts/att-air-stats "$SSH_TARGET":"$DEPLOY_DIR/charts/"
scp grafana/dashboards/*.json "$SSH_TARGET":"$DEPLOY_DIR/grafana/dashboards/"
scp deco_forwarder.py "$SSH_TARGET":"$DEPLOY_DIR/"
scp com.att-air-stats.deco-forwarder.plist "$SSH_TARGET":"~/Library/LaunchAgents/"

echo "=== 3. Updating host services, k8s secrets, and deploying Helm release (tag: $TAG) ==="
ssh "$SSH_TARGET" "
  set -euo pipefail
  export PATH=/usr/local/bin:\$PATH
  cd $DEPLOY_DIR

  # Ensure Colima Kubernetes is running
  if ! kubectl --context colima get nodes >/dev/null 2>&1; then
    echo 'Starting Colima with Kubernetes enabled...'
    colima start --cpu 3 --memory 6 --kubernetes
  fi
  kubectl config use-context colima >/dev/null 2>&1 || true

  # Ensure ~/deco.pass exists
  if [ ! -f ~/deco.pass ]; then
    touch ~/deco.pass
    chmod 600 ~/deco.pass
  fi

  # Reload Deco UPnP / Web API / Ookla speedtest forwarder via launchd
  launchctl unload ~/Library/LaunchAgents/com.att-air-stats.deco-forwarder.plist >/dev/null 2>&1 || true
  pkill -f '/deco_forwarder.py' 2>/dev/null || true
  sleep 1
  launchctl load -w ~/Library/LaunchAgents/com.att-air-stats.deco-forwarder.plist >/dev/null 2>&1 </dev/null
  sleep 1

  # Discover Deco BE63 RootDesc path
  DISCOVERED_PATH=\$(python3 - <<'PYEOF' 2>/dev/null || true
import socket, re
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.settimeout(2.0)
msg = 'M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n'
s.sendto(msg.encode(), ('192.168.68.1', 1900))
try:
    data, _ = s.recvfrom(2048)
    print(re.search(r'LOCATION:\s*http://[^/]+(/[^\r\n]+)', data.decode(), re.I).group(1).strip())
except Exception:
    pass
PYEOF
)
  DECO_DESC_PATH=\"\${DISCOVERED_PATH:-/nkizz/rootDesc.xml}\"
  echo \"Using Deco RootDesc path: \$DECO_DESC_PATH\"

  # Ensure MinIO credentials exist and native macOS MinIO is healthy
  if [ ! -f ~/minio.env ]; then
    GEN_PASS=\$(openssl rand -hex 16)
    printf 'MINIO_ROOT_USER=thanosadmin\nMINIO_ROOT_PASSWORD=%s\n' \"\$GEN_PASS\" > ~/minio.env
    chmod 600 ~/minio.env
  fi
  set -a
  source ~/minio.env
  set +a

  if ! curl -sf http://127.0.0.1:9000/minio/health/ready >/dev/null 2>&1; then
    echo 'ERROR: Native MinIO on :9000 is not ready! Verify com.att-air-stats.minio launchd service.'
    exit 1
  fi

  # Render Thanos S3 objstore.yml pointing at Colima host gateway IP (Lima maps host.lima.internal -> 192.168.5.2)
  HOST_GW=\$(colima ssh -- getent ahostsv4 host.lima.internal 2>/dev/null | awk 'NR==1{print \$1}' || true)
  HOST_GW=\"\${HOST_GW:-192.168.5.2}\"
  echo \"Using Colima host gateway IP: \$HOST_GW\"
  cat > thanos/objstore.yml <<OBJEOF
type: S3
config:
  bucket: thanos
  endpoint: \${HOST_GW}:9000
  access_key: \${MINIO_ROOT_USER}
  secret_key: \${MINIO_ROOT_PASSWORD}
  insecure: true
OBJEOF
  chmod 600 thanos/objstore.yml

  # Ensure namespace, Secrets, and Grafana dashboards ConfigMap exist
  kubectl create namespace $NAMESPACE --dry-run=client -o yaml | kubectl apply -f -

  kubectl create secret generic att-air-secrets \
    --namespace $NAMESPACE \
    --from-file=att-router.pass=/Users/luislarco/att-router.pass \
    --from-file=deco.pass=/Users/luislarco/deco.pass \
    --dry-run=client -o yaml | kubectl apply -f -

  kubectl create secret generic thanos-objstore \
    --namespace $NAMESPACE \
    --from-file=objstore.yml=thanos/objstore.yml \
    --dry-run=client -o yaml | kubectl apply -f -

  kubectl create configmap grafana-dashboards \
    --namespace $NAMESPACE \
    --from-file=grafana/dashboards/ \
    --dry-run=client -o yaml | kubectl apply -f -

  # Deploy / upgrade via Helm
  helm upgrade --install att-air-stats ./charts/att-air-stats \
    --namespace $NAMESPACE \
    --set hostGateway=\"\$HOST_GW\" \
    --set collector.image.tag=\"$TAG\" \
    --set webMonitor.image.tag=\"$TAG\" \
    --set collector.decoDescPath=\"\$DECO_DESC_PATH\" \
    --wait --timeout 5m

  echo '=== Helm Release Status ==='
  helm list -n $NAMESPACE
  echo '=== Pods ==='
  kubectl get pods -n $NAMESPACE -o wide
  echo '=== Services & Ingress ==='
  kubectl get svc,ingress -n $NAMESPACE
"
