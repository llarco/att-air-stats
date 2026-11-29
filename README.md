# AT&T Internet Air & TP-Link Deco BE63 Monitor

A full-stack home network & infrastructure observability platform built hermetically with Bazel 8 Bzlmod (`rules_go`, `rules_rust`, `rules_rust_prost`, `aspect_rules_js`, `hermetic_cc_toolchain`, and `rules_oci`):

- **Go Collector (`cmd/collector`)**: Scrapes diagnostics and signal quality metrics from an AT&T Internet Air (CGW450 All-Fi Hub) gateway, TP-Link Deco BE63 mesh network (UPnP IGD + authenticated local Web API + syslog churn), active TCP latency probes, and periodic/on-demand native Ookla speedtests. Exports metrics via OpenTelemetry / Prometheus / Thanos / MinIO.
- **Rust + React/TypeScript Mobile Web Monitor (`services/web-monitor`)**: Serves a mobile-first (iPhone-friendly) React + TypeScript web UI alongside a **ConnectRPC** API (defined in Protobuf at `//protos/monitoring/v1/monitoring.proto`) on port `80` (`http://joshuatree.local`), backed by Thanos Query and an east-west API to `collector` for on-demand speedtests.
- **Grafana + Thanos + MinIO**: Pre-provisioned Grafana dashboards (`:3000`) and unlimited long-term metrics storage on `/Volumes/LaCie`.

## Features

- **Mobile-Friendly Web Monitor (`http://joshuatree.local`)**: Clean dark-mode iOS/mobile UI displaying overall system health, Speedtest hero with one-tap **Run Speedtest** button, 5G cellular signal quality, active LAN/WAN latency probes, interactive time-series charts (`1H`–`30D`), Deco mesh nodes & searchable clients, and `joshuatree` host/Thanos/MinIO telemetry.
- **Programmatic & On-Demand Speedtests**: Runs periodic native Ookla speedtests (default: 1 hour) and exposes `POST /api/v1/speedtest/trigger` (invoked via `MonitoringService.TriggerSpeedtest` ConnectRPC) for manual runs.
- **AT&T Cellular Signal Diagnostics**: Logs into the AT&T gateway web portal (`192.168.1.254`) using the device's access code, extracting live 5G n77 Band measurements (RSRP, RSRQ, SINR) and network states (RAN Mode, Attach Status, SIM Status).
- **AT&T WAN Throughput**: Tracks raw packet, byte, drop, and error counters from `/cgi-bin/broadbandstatistics.ha`.
- **TP-Link Deco BE63 Telemetry**: Scrapes UPnP IGD + authenticated local Web API + syslog churn to track WAN status, router CPU/memory, mesh node backhaul speeds/signal, connected clients, and Wi-Fi disconnects / band switches.
- **Auto-Provisioned Dashboards**: Prometheus, Thanos, native MinIO, and Grafana containers pre-loaded with Internet & Infrastructure dashboards.

---

## Directory Structure

```text
├── BUILD.bazel              # Root Gazelle configuration
├── MODULE.bazel             # Bzlmod dependencies (Go, Rust, Prost, Zig CC, JS, OCI)
├── platforms/
│   └── BUILD.bazel          # Cross-compilation platform (//platforms:linux_amd64)
├── protos/
│   ├── BUILD.bazel          # Custom rust_prost_toolchain
│   └── monitoring/v1/
│       └── monitoring.proto # MonitoringService ConnectRPC protobuf schema
├── cmd/
│   └── collector/
│       ├── BUILD.bazel      # Go collector binary & OCI image targets
│       └── main.go          # Collector entrypoint, OTel loops, east-west API
├── pkg/
│   └── collector/           # AT&T, Deco UPnP/Web/Syslog, Probes, Speedtest collectors
├── services/
│   └── web-monitor/
│       ├── BUILD.bazel      # Rust binary, tests & OCI image targets
│       ├── src/             # Axum ConnectRPC + static SPA server (Rust)
│       └── web/             # Mobile-first React + TypeScript + Connect-ES UI
├── prometheus/
│   └── prometheus.yml       # Prometheus scrape targets configuration
├── grafana/
│   ├── provisioning/        # Auto-provisioning datasources & dashboards config
│   └── dashboards/          # Pre-built Internet & Infrastructure Grafana dashboards
├── deco_forwarder.py        # Host-level proxy (Deco UPnP/Web + native Ookla speedtest)
├── com.att-air-stats.deco-forwarder.plist # macOS launchd daemon configuration
├── deploy.sh                # Builds linux/amd64 OCI images via Bazel & deploys to joshuatree
└── docker-compose.yml       # Orchestrates running of the full container stack
```

---

## Prerequisites

- **Bazel 8** (for compilation and OCI packaging)
- **Docker** and **Docker Compose** (or **Colima** for macOS standalone container running)
- AT&T Access Code stored at `~/att-router.pass`
- TP-Link Deco local admin password stored at `~/deco.pass` (optional; enables CPU/memory, mesh node, and connected client telemetry via the Deco local Web API)

---

## Development

### 1. Build project locally
```bash
bazel build //...
```

### 2. Run the Go collector locally
Make sure `~/att-router.pass` is present.
```bash
bazel run //cmd/collector:collector
```
*Metrics are served at: [http://localhost:8080/metrics](http://localhost:8080/metrics)*

### 3. Build & test the Rust + React web monitor
```bash
bazel test //pkg/... //services/web-monitor:web_monitor_test
bazel build --platforms=//platforms:linux_amd64 //cmd/collector:tarball_file //services/web-monitor:tarball_file
```

### 4. Generate or update Bazel BUILD files
If you add new Go source files or imports:
```bash
bazel run //:gazelle
```

### 5. Tidy Go dependencies
```bash
bazel run @rules_go//go -- mod tidy
```

---

## Production Deployment (`joshuatree` via GHCR + Colima Kubernetes + Helm)

OCI images (`linux/amd64`) are built hermetically with Bazel `rules_oci` and pushed directly to **GitHub Container Registry (`ghcr.io/llarco/att-air-stats/{collector,web-monitor}`)** — no `scp` of image tarballs required. The stack runs on **Colima Kubernetes (`k3s`)** on `joshuatree` and is deployed via the Helm chart in [`charts/att-air-stats/`](charts/att-air-stats/).

### Long-Term Storage (Thanos + Native MinIO on `/Volumes/LaCie`)
- **Prometheus** retains 7 days locally (`2h` blocks) alongside **Thanos Sidecar** in the same pod/PVC, uploading 2-hour TSDB blocks to **MinIO** (`bucket: thanos`).
- **MinIO** runs natively on `joshuatree` via macOS `launchd` (`com.att-air-stats.minio.plist`) backed directly by `/Volumes/LaCie/att-air-stats/minio`, with credentials auto-generated at `~/minio.env`.
  - MinIO S3 API: `http://joshuatree.local:9000`
  - MinIO Web Console: `http://joshuatree.local:9001`
- **Thanos Compactor** compacts blocks and builds **5m** and **1h** downsampled resolutions with unlimited retention (`0d`).
- **Thanos Store Gateway** serves historical S3 blocks; **Thanos Query** (`http://joshuatree.local:19090`) merges live Prometheus + historical S3 data with auto-downsampling and backs both Grafana (`http://joshuatree.local:3000`) and the mobile Web Monitor (`http://joshuatree.local`).

### Deploy a new version
Authenticate Docker with GHCR once (`docker login ghcr.io -u llarco`), then run:
```bash
./deploy-helm.sh v0.1.0   # omit tag to use the current git short SHA
```

This script will:
1. Build and push `linux/amd64` images directly to GHCR via `bazel run //cmd/collector:push` and `bazel run //services/web-monitor:push`.
2. Sync the Helm chart, Grafana dashboards, and `deco_forwarder.py` to `joshuatree`.
3. Update Kubernetes Secrets (`att-air-secrets`, `thanos-objstore`) and the `grafana-dashboards` ConfigMap in namespace `monitoring`.
4. Run `helm upgrade --install att-air-stats ./charts/att-air-stats --namespace monitoring --wait`.

*(Legacy Docker Compose deployment is still preserved in `docker-compose.yml` and `deploy.sh`.)*

---

## Scraped Metrics

### Speedtest
- `speedtest_run_success`: `1` if latest speedtest was successful.
- `speedtest_download_mbps`: Latest download speed in Mbps.
- `speedtest_upload_mbps`: Latest upload speed in Mbps.
- `speedtest_latency_seconds`: Ping latency to speedtest server.

### AT&T Broadband Statistics
- `att_broadband_connection_up`: `1` if broadband status is Up.
- `att_broadband_rx_bytes`/`att_broadband_tx_bytes`: Total byte throughput counters.
- `att_broadband_rx_drops`/`att_broadband_tx_drops`: Dropped packet counters.

### AT&T 5G Cellular Status
- `att_cellular_rsrp_dbm`: Signal power.
- `att_cellular_rsrq_db`: Signal quality.
- `att_cellular_sinr_db`: Signal-to-Noise ratio.
- `att_cellular_ran_mode`: `1` = NR SA (5G Standalone), `2` = NR NSA, `3` = LTE, `0` = Other.
- `att_cellular_rrc_status`: `1` = Connected.

### TP-Link Deco BE63
- **UPnP IGD (no auth):**
  - `deco_wan_online`: `1` if Deco WAN interface is connected (also exposed as `google_wifi_wan_online` for compatibility).
  - `deco_wan_link`: `1` if physical WAN Ethernet link is Up (also exposed as `google_wifi_wan_link`).
  - `deco_uptime_seconds`: Deco router uptime (also exposed as `google_wifi_uptime_seconds`).
  - `deco_wan_rx_bytes`/`deco_wan_tx_bytes`: Cumulative bytes received and sent.
  - `deco_wan_rx_packets`/`deco_wan_tx_packets`: Cumulative packets received and sent.
  - `deco_wan_external_ip_info`: External WAN IP address info metric (`ip` label).
  - `deco_wan_nat_enabled`: `1` if NAT is enabled.
  - `deco_wan_has_error`: `1` if `LastConnectionError` is not `ERROR_NONE`.
  - `deco_upnp_port_mappings`: Number of active UPnP port forwarding mappings.
  - `deco_scrape_success`: `1` if the UPnP scrape was successful.
- **Local Web API (requires `~/deco.pass`):**
  - `deco_web_scrape_success`: `1` if the authenticated Web API scrape succeeded.
  - `deco_cpu_usage_percent` / `deco_memory_usage_percent`: Main Deco CPU & RAM utilization (0–100%).
  - `deco_mesh_nodes_total` / `deco_mesh_nodes_online`: Total and online Deco mesh node counts.
  - `deco_mesh_node_online`: Per-node online status labeled by `name`, `role`, `model`, `mac`, `ip`, `firmware`, and `connection`.
  - `deco_mesh_node_signal_level`: Per-node wireless backhaul signal level by `band`.
  - `deco_clients_online` / `deco_clients_total`: Online and total client counts.
  - `deco_clients_by_connection`: Online clients grouped by `connection` (`Wired`, `2.4GHz`, `5GHz`, `6GHz`, `MLO`).
  - `deco_clients_total_down_kbps` / `deco_clients_total_up_kbps`: Aggregate real-time client download/upload rate.
  - `deco_client_online`, `deco_client_down_kbps`, `deco_client_up_kbps`: Per-client status and real-time bandwidth.
