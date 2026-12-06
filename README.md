# AT&T Internet Air & TP-Link Deco BE63 Monitor

A full-stack home network observability application built hermetically with Bazel 8 Bzlmod (`rules_go`, `rules_rust`, `rules_rust_prost`, `aspect_rules_js`, `hermetic_cc_toolchain`, and `rules_oci`):

- **Go Collector (`cmd/collector`)**: Scrapes diagnostics and signal quality metrics from an AT&T Internet Air (CGW450 All-Fi Hub) gateway, TP-Link Deco BE63 mesh network (UPnP IGD + authenticated local Web API + syslog churn), active TCP latency probes, and periodic/on-demand native Ookla speedtests. Exports metrics via OpenTelemetry (OTLP gRPC) and exposes `/metrics` + `POST /api/v1/speedtest/trigger`.
- **Rust + React/TypeScript Mobile Web Monitor (`services/web-monitor`)**: Serves a mobile-first React + TypeScript web UI alongside a **ConnectRPC** API (defined in Protobuf at `//protos/monitoring/v1/monitoring.proto`), querying **Thanos Query** natively over gRPC and calling `collector` for on-demand speedtests.
- **Helm Chart (`charts/att-air-stats/`)**: Packages `collector` and `web-monitor` as an OCI Helm chart published to GHCR (`oci://ghcr.io/llarco/charts/att-air-stats`) so any Kubernetes / GitOps (ArgoCD) cluster can deploy and configure it cleanly.

## Features

- **Mobile-Friendly Web Monitor**: Dark-mode responsive UI displaying overall system health, Speedtest hero with one-tap **Run Speedtest** button, 5G cellular signal quality, active LAN/WAN latency probes, interactive time-series charts (`1H`–`30D`), Deco mesh node topology & backhaul utilization, per-device bandwidth & cumulative data history, and cluster/host service health.
- **Programmatic & On-Demand Speedtests**: Runs periodic Ookla speedtests (default: 1 hour) and exposes `POST /api/v1/speedtest/trigger` (invoked via `MonitoringService.TriggerSpeedtest` ConnectRPC) for manual runs.
- **AT&T Cellular Signal Diagnostics**: Logs into the AT&T gateway web portal (`192.168.1.254`) using the device's access code, extracting live 5G n77 Band measurements (RSRP, RSRQ, SINR) and network states (RAN Mode, Attach Status, SIM Status).
- **AT&T WAN Throughput**: Tracks raw packet, byte, drop, and error counters from `/cgi-bin/broadbandstatistics.ha`.
- **TP-Link Deco BE63 Telemetry**: Scrapes UPnP IGD + authenticated local Web API + syslog churn to track WAN status, router CPU/memory, mesh node backhaul speeds/signal, connected clients, per-device byte counters, and Wi-Fi disconnects / band switches.

---

## Directory Structure

```text
├── BUILD.bazel                  # Root Gazelle configuration
├── MODULE.bazel                 # Bzlmod dependencies (Go, Rust, Prost, Zig CC, JS, OCI)
├── platforms/
│   ├── BUILD.bazel              # Cross-compilation platform (//platforms:linux_amd64)
│   └── transition.bzl           # Bazel transition for host-native oci_push of linux/amd64 images
├── protos/
│   ├── BUILD.bazel              # Custom rust_prost_toolchain
│   ├── monitoring/v1/           # MonitoringService ConnectRPC protobuf schema
│   └── thanos/                  # Thanos Query Store/Query gRPC protobuf schema
├── cmd/
│   └── collector/
│       ├── BUILD.bazel          # Go collector binary, OCI image & GHCR oci_push target
│       └── main.go              # Collector entrypoint, OTel loops, east-west API
├── pkg/
│   └── collector/               # AT&T, Deco UPnP/Web/Syslog, Probes, Speedtest collectors
├── services/
│   └── web-monitor/
│       ├── BUILD.bazel          # Rust binary, tests, OCI image & GHCR oci_push target
│       ├── src/                 # Axum ConnectRPC + Thanos gRPC client + static SPA server
│       └── web/                 # Mobile-first React + TypeScript + Connect-ES UI
├── charts/
│   └── att-air-stats/           # Generic Kubernetes Helm chart (collector + web-monitor)
├── grafana/
│   └── dashboards/              # Reference Internet Grafana dashboard JSON
├── publish.sh                   # Tests, builds & pushes OCI images + OCI Helm chart to GHCR
└── docker-compose.yml           # Local all-in-one Docker Compose stack for development
```

---

## Prerequisites

- **Bazel 8** (for hermetic builds, tests, and OCI packaging)
- **Helm 3/4** (for packaging/pushing the OCI Helm chart)
- AT&T Access Code file (`ATT_PASS_PATH`, e.g. `./att-router.pass`)
- TP-Link Deco local admin password file (`DECO_PASS_PATH`, e.g. `./deco.pass`, optional)

---

## Development

### 1. Build & test
```bash
bazel build //...
bazel test //pkg/... //services/web-monitor:web_monitor_test //services/web-monitor/web:typecheck_test
```

### 2. Run the Go collector locally
```bash
ATT_PASS_PATH=~/att-router.pass DECO_PASS_PATH=~/deco.pass bazel run //cmd/collector:collector
```
*Metrics are served at: [http://localhost:8080/metrics](http://localhost:8080/metrics)*

### 3. Generate or update Bazel BUILD files
If you add new Go source files or imports:
```bash
bazel run //:gazelle
bazel run @rules_go//go -- mod tidy
```

---

## Publishing Releases (GHCR OCI Images + OCI Helm Chart)

Authenticate Docker/Helm with GHCR once (`docker login ghcr.io -u <github-user>`), then publish a versioned release:

```bash
./publish.sh 0.3.0
```

`publish.sh` will:
1. Run Go, Rust, and TypeScript tests via Bazel.
2. Cross-compile `linux/amd64` OCI images hermetically with Bazel `rules_oci` and push them to:
   - `ghcr.io/llarco/att-air-stats/collector:v<version>` (and `:latest`)
   - `ghcr.io/llarco/att-air-stats/web-monitor:v<version>` (and `:latest`)
3. Package [`charts/att-air-stats/`](charts/att-air-stats/) with matching `version` / `appVersion` and push it to:
   - `oci://ghcr.io/llarco/charts/att-air-stats:<version>`

---

## Deploying to Kubernetes (Helm / ArgoCD)

The Helm chart deploys `collector` and `web-monitor` into any Kubernetes cluster that already runs an OpenTelemetry Collector + Prometheus/Thanos stack.

### Direct Helm install
```bash
kubectl create namespace monitoring
kubectl -n monitoring create secret generic att-air-secrets \
  --from-file=att-router.pass=./att-router.pass \
  --from-file=deco.pass=./deco.pass

helm upgrade --install att-air-stats oci://ghcr.io/llarco/charts/att-air-stats \
  --version 0.3.0 \
  --namespace monitoring \
  --set collector.env.otelCollectorAddr=otel-collector:4317 \
  --set webMonitor.env.thanosUrl=http://thanos-query:10901
```

### GitOps (ArgoCD)
Point an ArgoCD `Application` directly at `repoURL: ghcr.io/llarco/charts`, `chart: att-air-stats`, `targetRevision: "0.3.0"` with your cluster-specific values (secret name, endpoints, and `webMonitor.service` exposure).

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
  - `deco_wan_online`: `1` if Deco WAN interface is connected.
  - `deco_wan_link`: `1` if physical WAN Ethernet link is Up.
  - `deco_uptime_seconds`: Deco router uptime.
  - `deco_wan_rx_bytes`/`deco_wan_tx_bytes`: Cumulative bytes received and sent.
  - `deco_wan_rx_packets`/`deco_wan_tx_packets`: Cumulative packets received and sent.
  - `deco_wan_external_ip_info`: External WAN IP address info metric (`ip` label).
  - `deco_wan_nat_enabled`: `1` if NAT is enabled.
  - `deco_wan_has_error`: `1` if `LastConnectionError` is not `ERROR_NONE`.
  - `deco_upnp_port_mappings`: Number of active UPnP port forwarding mappings.
  - `deco_scrape_success`: `1` if the UPnP scrape was successful.
- **Local Web API (requires `DECO_PASS_PATH`):**
  - `deco_web_scrape_success`: `1` if the authenticated Web API scrape succeeded.
  - `deco_cpu_usage_percent` / `deco_memory_usage_percent`: Main Deco CPU & RAM utilization (0–100%).
  - `deco_mesh_nodes_total` / `deco_mesh_nodes_online`: Total and online Deco mesh node counts.
  - `deco_mesh_node_online`: Per-node online status labeled by `name`, `role`, `model`, `mac`, `ip`, `firmware`, and `connection`.
  - `deco_mesh_node_signal_level`: Per-node wireless backhaul signal level by `band`.
  - `deco_clients_online` / `deco_clients_total`: Online and total client counts.
  - `deco_clients_by_connection`: Online clients grouped by `connection` (`Wired`, `2.4GHz`, `5GHz`, `6GHz`, `MLO`).
  - `deco_clients_total_down_kbps` / `deco_clients_total_up_kbps`: Aggregate real-time client download/upload rate.
  - `deco_client_online`, `deco_client_down_kbps`, `deco_client_up_kbps`: Per-client status and real-time bandwidth.
  - `deco_client_rx_bytes_total`, `deco_client_tx_bytes_total`: Integrated cumulative per-client data counters.
