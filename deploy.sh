#!/usr/bin/env bash
set -e

SSH_TARGET="joshuatree"
DEPLOY_DIR="~/att-air-stats"

echo "=== 1. Building Go collector & Rust+React web-monitor OCI images using Bazel ==="
bazel build --platforms=//platforms:linux_amd64 //cmd/collector:tarball_file //services/web-monitor:tarball_file

echo "=== 2. Creating deployment directories on remote host ($SSH_TARGET) ==="
ssh "$SSH_TARGET" "mkdir -p $DEPLOY_DIR/prometheus $DEPLOY_DIR/thanos $DEPLOY_DIR/grafana/provisioning/datasources $DEPLOY_DIR/grafana/provisioning/dashboards $DEPLOY_DIR/grafana/dashboards"

echo "=== 3. Copying configuration files to remote host ==="
scp docker-compose.yml "$SSH_TARGET":"$DEPLOY_DIR/"
scp otel-collector-config.yaml "$SSH_TARGET":"$DEPLOY_DIR/"
scp prometheus/prometheus.yml "$SSH_TARGET":"$DEPLOY_DIR/prometheus/"
scp grafana/provisioning/datasources/datasource.yml "$SSH_TARGET":"$DEPLOY_DIR/grafana/provisioning/datasources/"
scp grafana/provisioning/dashboards/dashboard.yml "$SSH_TARGET":"$DEPLOY_DIR/grafana/provisioning/dashboards/"
scp grafana/dashboards/*.json "$SSH_TARGET":"$DEPLOY_DIR/grafana/dashboards/"
scp deco_forwarder.py "$SSH_TARGET":"$DEPLOY_DIR/"
scp com.att-air-stats.deco-forwarder.plist "$SSH_TARGET":"~/Library/LaunchAgents/"

echo "=== 4. Copying OCI image tarballs to remote host ==="
scp bazel-bin/cmd/collector/tarball/tarball.tar "$SSH_TARGET":"$DEPLOY_DIR/collector_image.tar"
scp bazel-bin/services/web-monitor/tarball/tarball.tar "$SSH_TARGET":"$DEPLOY_DIR/web_monitor_image.tar"

echo "=== 5. Loading container image and restarting services on remote host ==="
ssh "$SSH_TARGET" "
  set -e
  export PATH=/usr/local/bin:\$PATH
  cd $DEPLOY_DIR
  
  echo 'Checking if Colima/Docker is running...'
  if ! colima status &> /dev/null; then
    echo 'Colima is not running. Starting Colima...'
    colima start --cpu 2 --memory 4
  fi
  docker context use colima >/dev/null 2>&1 || export DOCKER_HOST=\"unix://\$HOME/.colima/default/docker.sock\"

  echo 'Loading collector and web-monitor container images into Docker...'
  docker load -i collector_image.tar
  rm collector_image.tar
  docker load -i web_monitor_image.tar
  rm web_monitor_image.tar

  # Ensure ~/deco.pass exists as a regular file so Docker bind mount doesn't create a directory
  if [ ! -f ~/deco.pass ]; then
    echo 'Note: ~/deco.pass not found; creating empty placeholder file (populate it with your Deco admin password to enable Web API metrics).'
    touch ~/deco.pass
    chmod 600 ~/deco.pass
  fi

  # Manage Deco UPnP & Web API forwarder via launchd
  echo 'Starting Deco forwarder service via launchd...'
  launchctl unload ~/Library/LaunchAgents/com.att-air-stats.deco-forwarder.plist >/dev/null 2>&1 || true
  pkill -f '/deco_forwarder.py' 2>/dev/null || true
  sleep 1
  launchctl load -w ~/Library/LaunchAgents/com.att-air-stats.deco-forwarder.plist >/dev/null 2>&1 </dev/null
  sleep 1

  echo 'Discovering Deco BE63 RootDesc path...'
  DISCOVERED_PATH=$(python3 -c "
import socket, re
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.settimeout(2.0)
msg = 'M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n'
s.sendto(msg.encode(), ('192.168.68.1', 1900))
try:
    data, _ = s.recvfrom(2048)
    loc = re.search(r'LOCATION:\s*http://[^/]+(/[^\r\n]+)', data.decode(), re.I).group(1).strip()
    print(loc)
except:
    pass
" 2>/dev/null || true)

  if [ -n "\$DISCOVERED_PATH" ]; then
    echo "Discovered Deco path: \$DISCOVERED_PATH"
    echo "DECO_DESC_URL=http://host.docker.internal:19001\$DISCOVERED_PATH" > .env
  else
    echo "DECO_DESC_URL=http://host.docker.internal:19001/nkizz/rootDesc.xml" > .env
  fi

  # Ensure MinIO credentials exist on remote host (auto-generate if missing)
  if [ ! -f ~/minio.env ]; then
    echo 'Generating MinIO credentials in ~/minio.env...'
    GEN_PASS=\$(openssl rand -hex 16)
    printf 'MINIO_ROOT_USER=thanosadmin\nMINIO_ROOT_PASSWORD=%s\n' "\$GEN_PASS" > ~/minio.env
    chmod 600 ~/minio.env
  fi
  cat ~/minio.env >> .env
  chmod 600 .env

  # Render Thanos S3 objstore config from ~/minio.env (points to native macOS MinIO on host)
  set -a
  source ~/minio.env
  set +a
  cat > thanos/objstore.yml <<OBJEOF
type: S3
config:
  bucket: thanos
  endpoint: host.docker.internal:9000
  access_key: \${MINIO_ROOT_USER}
  secret_key: \${MINIO_ROOT_PASSWORD}
  insecure: true
OBJEOF
  chmod 644 thanos/objstore.yml

  if [ ! -d /Volumes/LaCie/att-air-stats/minio ] || [ ! -w /Volumes/LaCie/att-air-stats/minio ]; then
    echo 'ERROR: /Volumes/LaCie/att-air-stats/minio does not exist or is not writable!'
    exit 1
  fi

  # Start/reload native macOS MinIO directly via launchd (so macOS privacy permissions apply only to minio)
  echo 'Starting native MinIO service via launchd...'
  cat > ~/Library/LaunchAgents/com.att-air-stats.minio.plist <<PLISTEOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.att-air-stats.minio</string>
    <key>ProgramArguments</key>
    <array>
        <string>/usr/local/opt/minio/bin/minio</string>
        <string>server</string>
        <string>/Volumes/LaCie/att-air-stats/minio</string>
        <string>--address</string>
        <string>:9000</string>
        <string>--console-address</string>
        <string>:9001</string>
    </array>
    <key>EnvironmentVariables</key>
    <dict>
        <key>MINIO_ROOT_USER</key>
        <string>\${MINIO_ROOT_USER}</string>
        <key>MINIO_ROOT_PASSWORD</key>
        <string>\${MINIO_ROOT_PASSWORD}</string>
        <key>MINIO_PROMETHEUS_AUTH_TYPE</key>
        <string>public</string>
    </dict>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>/Users/luislarco/att-air-stats/minio.log</string>
    <key>StandardErrorPath</key>
    <string>/Users/luislarco/att-air-stats/minio.log</string>
    <key>WorkingDirectory</key>
    <string>/Users/luislarco/att-air-stats</string>
</dict>
</plist>
PLISTEOF
  chmod 600 ~/Library/LaunchAgents/com.att-air-stats.minio.plist
  launchctl unload ~/Library/LaunchAgents/com.att-air-stats.minio.plist >/dev/null 2>&1 || true
  pkill -f '/minio server' 2>/dev/null || true
  sleep 1
  launchctl load -w ~/Library/LaunchAgents/com.att-air-stats.minio.plist >/dev/null 2>&1 </dev/null
  MINIO_ONLINE=0
  for i in \$(seq 1 15); do
    if curl -si http://127.0.0.1:9000/minio/health/ready 2>/dev/null | grep -qi 'X-Minio-Server-Status:'; then
      if ! curl -si http://127.0.0.1:9000/minio/health/ready 2>/dev/null | grep -qi 'X-Minio-Server-Status: offline'; then
        MINIO_ONLINE=1
        break
      fi
    elif curl -sf http://127.0.0.1:9000/minio/health/ready >/dev/null 2>&1; then
      MINIO_ONLINE=1
      break
    fi
    sleep 1
  done
  if [ "\$MINIO_ONLINE" != "1" ]; then
    echo 'ERROR: MinIO started via launchd but reports offline (macOS Privacy & Security blocked access to /Volumes/LaCie).'
    echo 'On joshuatree, grant Full Disk Access (or click Allow on the Removable Volumes prompt) for /usr/local/opt/minio/bin/minio, then re-run ./deploy.sh.'
    exit 1
  fi
  echo 'MinIO is online on :9000!'

  # Ensure S3 bucket 'thanos' exists via AWS SigV4 PUT
  python3 - <<'PYEOF'
import datetime, hashlib, hmac, os, urllib.request, urllib.error

access_key = os.environ['MINIO_ROOT_USER']
secret_key = os.environ['MINIO_ROOT_PASSWORD']
host = '127.0.0.1:9000'
bucket = 'thanos'
region = 'us-east-1'
service = 's3'

now = datetime.datetime.now(datetime.timezone.utc)
amz_date = now.strftime('%Y%m%dT%H%M%SZ')
date_stamp = now.strftime('%Y%m%d')
payload_hash = hashlib.sha256(b'').hexdigest()
canonical_headers = f'host:{host}\nx-amz-content-sha256:{payload_hash}\nx-amz-date:{amz_date}\n'
signed_headers = 'host;x-amz-content-sha256;x-amz-date'
canonical_req = f'PUT\n/{bucket}\n\n{canonical_headers}\n{signed_headers}\n{payload_hash}'
scope = f'{date_stamp}/{region}/{service}/aws4_request'
string_to_sign = f'AWS4-HMAC-SHA256\n{amz_date}\n{scope}\n' + hashlib.sha256(canonical_req.encode()).hexdigest()

def sign(key, msg):
    return hmac.new(key, msg.encode(), hashlib.sha256).digest()

k_date = sign(('AWS4' + secret_key).encode(), date_stamp)
k_region = sign(k_date, region)
k_service = sign(k_region, service)
k_signing = sign(k_service, 'aws4_request')
signature = hmac.new(k_signing, string_to_sign.encode(), hashlib.sha256).hexdigest()
auth = f'AWS4-HMAC-SHA256 Credential={access_key}/{scope}, SignedHeaders={signed_headers}, Signature={signature}'

req = urllib.request.Request(
    f'http://{host}/{bucket}',
    method='PUT',
    headers={'Host': host, 'x-amz-content-sha256': payload_hash, 'x-amz-date': amz_date, 'Authorization': auth},
)
try:
    with urllib.request.urlopen(req, timeout=5) as resp:
        print(f'Created S3 bucket {bucket} (HTTP {resp.status})')
except urllib.error.HTTPError as e:
    if e.code == 409:
        print(f'S3 bucket {bucket} already exists')
    else:
        raise RuntimeError(f'Failed creating bucket {bucket}: HTTP {e.code} {e.read().decode()}')
PYEOF

  echo 'Restarting monitoring stack...'
  /usr/local/Cellar/docker-compose/*/bin/docker-compose down --remove-orphans || true
  /usr/local/Cellar/docker-compose/*/bin/docker-compose up -d --remove-orphans

  echo 'Monitoring stack started successfully!'
  echo 'Running containers:'
  docker ps
"
