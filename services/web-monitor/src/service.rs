use std::collections::HashMap;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use monitoring_proto::monitoring::v1::{
    BackhaulLink, BandCount, CellularSnapshot, ClientFlap, CollectorStatus, ConnectedClient,
    DataPoint, DecoSnapshot, GetClientHistoryRequest, GetClientHistoryResponse, GetClientsRequest,
    GetClientsResponse, GetOverviewRequest, GetOverviewResponse, GetTimeSeriesRequest,
    GetTimeSeriesResponse, HealthSummary, HostSnapshot, MeshNode, MetricSeries,
    NetworkHealthSnapshot, ProbeStatus, SeriesCategory, ServiceTarget, SpeedtestSnapshot,
    StorageSnapshot, TimeRange, TriggerSpeedtestRequest, TriggerSpeedtestResponse,
};
use serde::Deserialize;

use crate::connect::ConnectError;
use crate::thanos::{InstantSample, ThanosClient};

#[derive(Clone)]
pub struct MonitoringServiceImpl {
    thanos: ThanosClient,
    collector_url: String,
    collector_http: reqwest::Client,
}

#[derive(Deserialize)]
struct CollectorSpeedtestResp {
    download_mbps: f64,
    upload_mbps: f64,
    ping_ms: f64,
    ping_jitter_ms: f64,
    download_latency_ms: f64,
    upload_latency_ms: f64,
    last_run_unix: i64,
    ok: bool,
    already_running: bool,
}

impl MonitoringServiceImpl {
    pub fn new(thanos_url: String, collector_url: String) -> Self {
        let collector_http = reqwest::Client::builder()
            .timeout(Duration::from_secs(110))
            .build()
            .expect("failed to build collector http client");
        Self {
            thanos: ThanosClient::new(thanos_url),
            collector_url: collector_url.trim_end_matches('/').to_string(),
            collector_http,
        }
    }

    pub async fn get_overview(
        &self,
        _req: GetOverviewRequest,
    ) -> Result<GetOverviewResponse, ConnectError> {
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs() as i64;

        let (speedtest, cellular, deco, network_health, host, storage) = tokio::join!(
            self.fetch_speedtest(),
            self.fetch_cellular(),
            self.fetch_deco(),
            self.fetch_network_health(),
            self.fetch_host(),
            self.fetch_storage(),
        );

        let health = compute_health(&cellular, &deco, &network_health, &host, &storage);

        Ok(GetOverviewResponse {
            timestamp_unix: now,
            health: Some(health),
            speedtest: Some(speedtest),
            cellular: Some(cellular),
            deco: Some(deco),
            network_health: Some(network_health),
            host: Some(host),
            storage: Some(storage),
        })
    }

    async fn fetch_speedtest(&self) -> SpeedtestSnapshot {
        let (dl, ul, lat_s, jitter, dl_lat, ul_lat, last_run, ok) = tokio::join!(
            self.thanos.query_scalar("speedtest_download_mbps"),
            self.thanos.query_scalar("speedtest_upload_mbps"),
            self.thanos.query_scalar("speedtest_latency_seconds"),
            self.thanos.query_scalar("speedtest_ping_jitter_ms"),
            self.thanos.query_scalar("speedtest_download_latency_ms"),
            self.thanos.query_scalar("speedtest_upload_latency_ms"),
            self.thanos.query_scalar("speedtest_last_run_timestamp_seconds"),
            self.thanos.query_scalar("speedtest_run_success"),
        );

        SpeedtestSnapshot {
            download_mbps: dl,
            upload_mbps: ul,
            ping_ms: lat_s * 1000.0,
            ping_jitter_ms: jitter,
            download_latency_ms: dl_lat,
            upload_latency_ms: ul_lat,
            last_run_unix: last_run as i64,
            ok: ok >= 0.5,
        }
    }

    async fn fetch_cellular(&self) -> CellularSnapshot {
        let (
            rsrp,
            rsrq,
            sinr,
            ran_mode,
            attached,
            rrc,
            sim_ok,
            bb_up,
            rx_bps,
            tx_bps,
            tx_drops,
            rx_drops,
            errs,
        ) = tokio::join!(
            self.thanos.query_scalar("att_cellular_rsrp_dbm"),
            self.thanos.query_scalar("att_cellular_rsrq_db"),
            self.thanos.query_scalar("att_cellular_sinr_db"),
            self.thanos.query_scalar("att_cellular_ran_mode"),
            self.thanos.query_scalar("att_cellular_attach_status"),
            self.thanos.query_scalar("att_cellular_rrc_status"),
            self.thanos.query_scalar("att_cellular_sim_status"),
            self.thanos.query_scalar("att_broadband_connection_up"),
            self.thanos.query_scalar("rate(att_broadband_rx_bytes[1m]) * 8"),
            self.thanos.query_scalar("rate(att_broadband_tx_bytes[1m]) * 8"),
            self.thanos.query_scalar("rate(att_broadband_tx_drops[1m])"),
            self.thanos.query_scalar("rate(att_broadband_rx_drops[1m])"),
            self.thanos.query_scalar(
                "rate(att_broadband_rx_errors[1m]) + rate(att_broadband_tx_errors[1m])"
            ),
        );

        let mode_i = ran_mode.round() as i32;
        let label = match mode_i {
            1 => "5G NR SA",
            2 => "5G NR NSA",
            3 => "4G LTE",
            _ => "Offline",
        }
        .to_string();

        CellularSnapshot {
            rsrp_dbm: rsrp,
            rsrq_db: rsrq,
            sinr_db: sinr,
            ran_mode: mode_i,
            ran_mode_label: label,
            attached: attached >= 0.5,
            rrc_connected: rrc >= 0.5,
            sim_ok: sim_ok >= 0.5,
            broadband_up: bb_up >= 0.5,
            rx_bps,
            tx_bps,
            tx_drops_per_sec: tx_drops,
            rx_drops_per_sec: rx_drops,
            errors_per_sec: errs,
        }
    }

    async fn fetch_deco(&self) -> DecoSnapshot {
        let (
            wan_online,
            wan_link,
            uptime,
            nat,
            upnp_maps,
            cpu,
            mem,
            nodes_online,
            nodes_total,
            clients_online,
            clients_total,
            wan_rx,
            wan_tx,
        ) = tokio::join!(
            self.thanos.query_scalar("deco_wan_online"),
            self.thanos.query_scalar("deco_wan_link"),
            self.thanos.query_scalar("deco_uptime_seconds"),
            self.thanos.query_scalar("deco_wan_nat_enabled"),
            self.thanos.query_scalar("deco_upnp_port_mappings"),
            self.thanos.query_scalar("deco_cpu_usage_percent"),
            self.thanos.query_scalar("deco_memory_usage_percent"),
            self.thanos.query_scalar("deco_mesh_nodes_online"),
            self.thanos.query_scalar("deco_mesh_nodes_total"),
            self.thanos.query_scalar("deco_clients_online"),
            self.thanos.query_scalar("deco_clients_total"),
            self.thanos.query_scalar("rate(deco_wan_rx_bytes[1m]) * 8"),
            self.thanos.query_scalar("rate(deco_wan_tx_bytes[1m]) * 8"),
        );

        let (
            ext_ip_res,
            err_res,
            bands_res,
            nodes_res,
            bh_rx_res,
            bh_tx_res,
            bh_dbm_res,
            bh_lvl_res,
            node_clients_res,
            node_down_res,
            node_up_res,
            node_util_res,
        ) = tokio::join!(
            self.thanos.query_instant("deco_wan_external_ip_info"),
            self.thanos.query_instant("deco_wan_has_error"),
            self.thanos.query_instant("deco_clients_by_connection"),
            self.thanos.query_instant("deco_mesh_node_online"),
            self.thanos.query_instant("deco_mesh_node_backhaul_rx_mbps"),
            self.thanos.query_instant("deco_mesh_node_backhaul_tx_mbps"),
            self.thanos.query_instant("deco_mesh_node_signal_dbm"),
            self.thanos.query_instant("deco_mesh_node_signal_level"),
            self.thanos.query_instant("deco_mesh_node_clients_online"),
            self.thanos.query_instant("deco_mesh_node_traffic_down_mbps"),
            self.thanos.query_instant("deco_mesh_node_traffic_up_mbps"),
            self.thanos.query_instant("deco_mesh_node_backhaul_util_percent"),
        );

        let external_ip = ext_ip_res
            .ok()
            .and_then(|v| v.first().and_then(|s| s.metric.get("ip").cloned()))
            .unwrap_or_default();

        let wan_error = err_res
            .ok()
            .and_then(|v| v.first().and_then(|s| s.metric.get("error").cloned()))
            .unwrap_or_else(|| "ERROR_NONE".to_string());

        let mut clients_by_band: Vec<BandCount> = bands_res
            .unwrap_or_default()
            .into_iter()
            .map(|s| BandCount {
                band: s.metric.get("connection").cloned().unwrap_or_default(),
                count: s.value.round() as i32,
            })
            .collect();
        clients_by_band.sort_by(|a, b| b.count.cmp(&a.count));

        // Index backhaul stats by (mac, band)
        let mut bh_map: HashMap<(String, String), BackhaulLink> = HashMap::new();
        for s in bh_rx_res.unwrap_or_default() {
            let key = mac_band_key(&s);
            let entry = bh_map.entry(key.clone()).or_insert_with(|| BackhaulLink {
                band: key.1,
                ..Default::default()
            });
            entry.rx_mbps = s.value;
        }
        for s in bh_tx_res.unwrap_or_default() {
            let key = mac_band_key(&s);
            let entry = bh_map.entry(key.clone()).or_insert_with(|| BackhaulLink {
                band: key.1,
                ..Default::default()
            });
            entry.tx_mbps = s.value;
        }
        for s in bh_dbm_res.unwrap_or_default() {
            let key = mac_band_key(&s);
            let entry = bh_map.entry(key.clone()).or_insert_with(|| BackhaulLink {
                band: key.1,
                ..Default::default()
            });
            entry.signal_dbm = s.value;
        }
        for s in bh_lvl_res.unwrap_or_default() {
            let key = mac_band_key(&s);
            let entry = bh_map.entry(key.clone()).or_insert_with(|| BackhaulLink {
                band: key.1,
                ..Default::default()
            });
            entry.signal_level = s.value.round() as i32;
        }

        let mut node_clients_map: HashMap<String, i32> = HashMap::new();
        for s in node_clients_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                node_clients_map.insert(mac.clone(), s.value.round() as i32);
            }
        }
        let mut node_down_map: HashMap<String, f64> = HashMap::new();
        for s in node_down_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                node_down_map.insert(mac.clone(), s.value);
            }
        }
        let mut node_up_map: HashMap<String, f64> = HashMap::new();
        for s in node_up_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                node_up_map.insert(mac.clone(), s.value);
            }
        }
        let mut node_util_map: HashMap<String, f64> = HashMap::new();
        for s in node_util_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                node_util_map.insert(mac.clone(), s.value);
            }
        }

        let mut nodes: Vec<MeshNode> = nodes_res
            .unwrap_or_default()
            .into_iter()
            .map(|s| {
                let mac = s.metric.get("mac").cloned().unwrap_or_default();
                let mut backhaul: Vec<BackhaulLink> = bh_map
                    .iter()
                    .filter(|((m, _), _)| m == &mac)
                    .map(|(_, v)| v.clone())
                    .collect();
                backhaul.sort_by(|a, b| a.band.cmp(&b.band));

                let clients_online = node_clients_map.get(&mac).copied().unwrap_or(0);
                let traffic_down_mbps = node_down_map.get(&mac).copied().unwrap_or(0.0);
                let traffic_up_mbps = node_up_map.get(&mac).copied().unwrap_or(0.0);
                let backhaul_util_percent = node_util_map.get(&mac).copied().unwrap_or(0.0);

                MeshNode {
                    name: s.metric.get("name").cloned().unwrap_or_default(),
                    role: s.metric.get("role").cloned().unwrap_or_default(),
                    model: s.metric.get("model").cloned().unwrap_or_default(),
                    mac,
                    ip: s.metric.get("ip").cloned().unwrap_or_default(),
                    firmware: s.metric.get("firmware").cloned().unwrap_or_default(),
                    connection: s.metric.get("connection").cloned().unwrap_or_default(),
                    online: s.value >= 0.5,
                    backhaul,
                    clients_online,
                    traffic_down_mbps,
                    traffic_up_mbps,
                    backhaul_util_percent,
                }
            })
            .collect();
        nodes.sort_by(|a, b| {
            let a_master = a.role == "master";
            let b_master = b.role == "master";
            b_master.cmp(&a_master).then_with(|| a.name.cmp(&b.name))
        });

        DecoSnapshot {
            wan_online: wan_online >= 0.5,
            wan_link_up: wan_link >= 0.5,
            uptime_seconds: uptime,
            external_ip,
            nat_enabled: nat >= 0.5,
            wan_error,
            upnp_port_mappings: upnp_maps.round() as i32,
            cpu_percent: cpu,
            memory_percent: mem,
            nodes_online: nodes_online.round() as i32,
            nodes_total: nodes_total.round() as i32,
            clients_online: clients_online.round() as i32,
            clients_total: clients_total.round() as i32,
            wan_rx_bps: wan_rx,
            wan_tx_bps: wan_tx,
            clients_by_band,
            nodes,
        }
    }

    async fn fetch_network_health(&self) -> NetworkHealthSnapshot {
        let (
            probe_up,
            probe_rtt,
            probe_jitter,
            probe_loss,
            disconn_1h,
            assoc_pm,
            dhcp_pm,
            arp_pm,
            wan_pm,
            top_disc,
            top_band,
        ) = tokio::join!(
            self.thanos.query_instant("network_probe_success"),
            self.thanos.query_instant("network_probe_rtt_ms"),
            self.thanos.query_instant("network_probe_jitter_ms"),
            self.thanos.query_instant("network_probe_loss_ratio * 100"),
            self.thanos
                .query_scalar("increase(deco_syslog_client_disconnects_total[1h])"),
            self.thanos
                .query_scalar("rate(deco_syslog_client_assoc_events_total[5m]) * 60"),
            self.thanos
                .query_scalar("rate(deco_syslog_dhcp_acks_total[5m]) * 60"),
            self.thanos
                .query_scalar("rate(deco_syslog_arp_misses_total[5m]) * 60"),
            self.thanos
                .query_scalar("rate(deco_syslog_wan_errors_total[5m]) * 60"),
            self.thanos.query_instant(
                r#"topk(8, round(increase(deco_client_flaps_total{reason="disconnect"}[1h])) > 0)"#
            ),
            self.thanos.query_instant(
                r#"topk(8, round(increase(deco_client_flaps_total{reason="band_change"}[1h])) > 0)"#
            ),
        );

        let mut pmap: HashMap<String, ProbeStatus> = HashMap::new();
        for s in probe_up.unwrap_or_default() {
            let target = s.metric.get("target").cloned().unwrap_or_default();
            let addr = s.metric.get("address").cloned().unwrap_or_default();
            let entry = pmap.entry(target.clone()).or_insert_with(|| ProbeStatus {
                target,
                address: addr,
                ..Default::default()
            });
            entry.up = s.value >= 0.5;
        }
        for s in probe_rtt.unwrap_or_default() {
            let target = s.metric.get("target").cloned().unwrap_or_default();
            if let Some(p) = pmap.get_mut(&target) {
                p.rtt_ms = s.value;
            }
        }
        for s in probe_jitter.unwrap_or_default() {
            let target = s.metric.get("target").cloned().unwrap_or_default();
            if let Some(p) = pmap.get_mut(&target) {
                p.jitter_ms = s.value;
            }
        }
        for s in probe_loss.unwrap_or_default() {
            let target = s.metric.get("target").cloned().unwrap_or_default();
            if let Some(p) = pmap.get_mut(&target) {
                p.loss_percent = s.value;
            }
        }
        let mut probes: Vec<ProbeStatus> = pmap.into_values().collect();
        probes.sort_by(|a, b| a.target.cmp(&b.target));

        let map_flaps = |res: Result<Vec<InstantSample>, String>| -> Vec<ClientFlap> {
            let mut v: Vec<ClientFlap> = res
                .unwrap_or_default()
                .into_iter()
                .map(|s| ClientFlap {
                    name: s.metric.get("name").cloned().unwrap_or_default(),
                    mac: s.metric.get("mac").cloned().unwrap_or_default(),
                    count_1h: s.value,
                })
                .collect();
            v.sort_by(|a, b| b.count_1h.total_cmp(&a.count_1h));
            v
        };

        NetworkHealthSnapshot {
            probes,
            wifi_disconnects_1h: disconn_1h,
            wifi_assoc_per_min: assoc_pm,
            dhcp_acks_per_min: dhcp_pm,
            arp_misses_per_min: arp_pm,
            wan_warnings_per_min: wan_pm,
            top_disconnects_1h: map_flaps(top_disc),
            top_band_switches_1h: map_flaps(top_band),
        }
    }

    async fn fetch_host(&self) -> HostSnapshot {
        let (
            cpu,
            mem_pct,
            mem_active,
            mem_wired,
            mem_comp,
            mem_swap,
            mem_total,
            load1,
            load5,
            load15,
            ssd_avail,
            ssd_total,
            lacie_avail,
            lacie_total,
            uptime,
            net_rx,
            net_tx,
        ) = tokio::join!(
            self.thanos.query_scalar(
                r#"(1 - avg(rate(node_cpu_seconds_total{job="macos-host",mode="idle"}[1m]))) * 100"#
            ),
            self.thanos.query_scalar(
                r#"((node_memory_active_bytes{job="macos-host"} + node_memory_wired_bytes{job="macos-host"} + node_memory_compressed_bytes{job="macos-host"}) / node_memory_total_bytes{job="macos-host"}) * 100"#
            ),
            self.thanos.query_scalar(r#"node_memory_active_bytes{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_memory_wired_bytes{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_memory_compressed_bytes{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_memory_swap_used_bytes{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_memory_total_bytes{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_load1{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_load5{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_load15{job="macos-host"}"#),
            self.thanos.query_scalar(r#"node_filesystem_avail_bytes{job="macos-host",mountpoint="/"}"#),
            self.thanos.query_scalar(r#"node_filesystem_size_bytes{job="macos-host",mountpoint="/"}"#),
            self.thanos.query_scalar(r#"node_filesystem_avail_bytes{job="macos-host",mountpoint="/Volumes/LaCie"}"#),
            self.thanos.query_scalar(r#"node_filesystem_size_bytes{job="macos-host",mountpoint="/Volumes/LaCie"}"#),
            self.thanos.query_scalar(r#"time() - node_boot_time_seconds{job="macos-host"}"#),
            self.thanos.query_scalar(r#"sum(rate(node_network_receive_bytes_total{job="macos-host",device=~"en0|en1"}[1m])) * 8"#),
            self.thanos.query_scalar(r#"sum(rate(node_network_transmit_bytes_total{job="macos-host",device=~"en0|en1"}[1m])) * 8"#),
        );

        HostSnapshot {
            hostname: "joshuatree".to_string(),
            cpu_percent: cpu,
            memory_percent: mem_pct,
            memory_active_bytes: mem_active,
            memory_wired_bytes: mem_wired,
            memory_compressed_bytes: mem_comp,
            memory_swap_used_bytes: mem_swap,
            memory_total_bytes: mem_total,
            load_1m: load1,
            load_5m: load5,
            load_15m: load15,
            ssd_avail_bytes: ssd_avail,
            ssd_total_bytes: ssd_total,
            lacie_avail_bytes: lacie_avail,
            lacie_total_bytes: lacie_total,
            uptime_seconds: uptime,
            net_rx_bps: net_rx,
            net_tx_bps: net_tx,
        }
    }

    async fn fetch_storage(&self) -> StorageSnapshot {
        let (
            minio_health,
            minio_drives,
            bucket_bytes,
            bucket_objs,
            store_blocks,
            compactor_halted,
            thanos_qps,
            minio_qps,
            minio_err_qps,
            minio_in,
            minio_out,
            prom_series,
            prom_samples,
        ) = tokio::join!(
            self.thanos.query_scalar("minio_cluster_health_status"),
            self.thanos.query_scalar("minio_cluster_drive_online_total"),
            self.thanos
                .query_scalar(r#"minio_bucket_usage_total_bytes{bucket="thanos"}"#),
            self.thanos
                .query_scalar(r#"minio_bucket_usage_object_total{bucket="thanos"}"#),
            self.thanos.query_scalar("thanos_bucket_store_blocks_loaded"),
            self.thanos.query_scalar("thanos_compact_halted"),
            self.thanos.query_scalar(
                r#"(sum(rate(http_requests_total{job="thanos",instance="thanos-query:9090"}[1m])) or vector(0)) + (sum(rate(grpc_server_handled_total{job="thanos",instance="thanos-query:9090",grpc_service="thanos.Query"}[1m])) or vector(0))"#
            ),
            self.thanos.query_scalar("sum(rate(minio_s3_requests_total[1m]))"),
            self.thanos.query_scalar(
                "sum(rate(minio_s3_requests_errors_total[1m])) + sum(rate(minio_s3_requests_4xx_errors_total[1m]))"
            ),
            self.thanos.query_scalar("sum(rate(minio_s3_traffic_received_bytes[1m]))"),
            self.thanos.query_scalar("sum(rate(minio_s3_traffic_sent_bytes[1m]))"),
            self.thanos.query_scalar("prometheus_tsdb_head_series"),
            self.thanos
                .query_scalar("sum(rate(prometheus_tsdb_head_samples_appended_total[1m]))"),
        );

        let (up_res, rss_res, otel_rss, otel_cpu, cpu_res, deco_upnp, deco_web, att_ok, st_ok) = tokio::join!(
            self.thanos.query_instant("up"),
            self.thanos.query_instant("process_resident_memory_bytes"),
            self.thanos.query_scalar("otelcol_process_memory_rss"),
            self.thanos.query_scalar("rate(otelcol_process_cpu_seconds[1m])"),
            self.thanos.query_instant("rate(process_cpu_seconds_total[1m])"),
            self.thanos.query_scalar("deco_scrape_success"),
            self.thanos.query_scalar("deco_web_scrape_success"),
            self.thanos.query_scalar("att_broadband_scrape_success"),
            self.thanos.query_scalar("speedtest_run_success"),
        );

        let mut rss_map: HashMap<(String, String), f64> = HashMap::new();
        for s in rss_res.unwrap_or_default() {
            rss_map.insert(
                (
                    s.metric.get("job").cloned().unwrap_or_default(),
                    s.metric.get("instance").cloned().unwrap_or_default(),
                ),
                s.value,
            );
        }
        let mut cpu_map: HashMap<(String, String), f64> = HashMap::new();
        for s in cpu_res.unwrap_or_default() {
            cpu_map.insert(
                (
                    s.metric.get("job").cloned().unwrap_or_default(),
                    s.metric.get("instance").cloned().unwrap_or_default(),
                ),
                s.value,
            );
        }

        let mut minio_seen = false;
        let mut minio_all_up = true;
        let mut raw_services: Vec<(u8, ServiceTarget)> = Vec::new();

        for s in up_res.unwrap_or_default() {
            let job = s.metric.get("job").cloned().unwrap_or_default();
            let inst = s.metric.get("instance").cloned().unwrap_or_default();
            let is_up = s.value >= 0.5;

            // Consolidate minio-cluster, minio-node, and minio-bucket scrapes into one MinIO service.
            if job.starts_with("minio-") {
                minio_seen = true;
                if !is_up {
                    minio_all_up = false;
                }
                continue;
            }

            let mem = if job == "otel-collector" {
                otel_rss
            } else {
                rss_map.get(&(job.clone(), inst.clone())).copied().unwrap_or(0.0)
            };
            let cpu = if job == "otel-collector" {
                otel_cpu
            } else {
                cpu_map.get(&(job.clone(), inst.clone())).copied().unwrap_or(0.0)
            };

            let (order, display_name, category, description, clean_inst) =
                describe_service(&job, &inst);

            raw_services.push((
                order,
                ServiceTarget {
                    job,
                    instance: clean_inst,
                    up: is_up,
                    memory_bytes: mem,
                    cpu_cores: cpu,
                    display_name,
                    category,
                    description,
                },
            ));
        }

        if minio_seen {
            raw_services.push((
                90,
                ServiceTarget {
                    job: "minio".to_string(),
                    instance: "joshuatree:9000".to_string(),
                    up: minio_all_up,
                    memory_bytes: 0.0,
                    cpu_cores: 0.0,
                    display_name: "MinIO".to_string(),
                    category: "Host & Storage".to_string(),
                    description: "S3 object storage on LaCie".to_string(),
                },
            ));
        }

        raw_services.sort_by(|a, b| a.0.cmp(&b.0).then_with(|| a.1.display_name.cmp(&b.1.display_name)));
        let services: Vec<ServiceTarget> = raw_services.into_iter().map(|(_, s)| s).collect();

        let collectors = vec![
            CollectorStatus {
                name: "Deco UPnP".to_string(),
                ok: deco_upnp >= 0.5,
            },
            CollectorStatus {
                name: "Deco Web API".to_string(),
                ok: deco_web >= 0.5,
            },
            CollectorStatus {
                name: "AT&T Gateway".to_string(),
                ok: att_ok >= 0.5,
            },
            CollectorStatus {
                name: "Speedtest".to_string(),
                ok: st_ok >= 0.5,
            },
        ];

        StorageSnapshot {
            minio_healthy: minio_health >= 0.5,
            minio_drives_online: minio_drives.round() as i32,
            bucket_bytes,
            bucket_objects: bucket_objs.round() as i64,
            thanos_store_blocks: store_blocks.round() as i32,
            compactor_halted: compactor_halted >= 0.5,
            thanos_query_qps: thanos_qps,
            minio_s3_qps: minio_qps,
            minio_error_qps: minio_err_qps,
            minio_in_bps: minio_in,
            minio_out_bps: minio_out,
            prometheus_head_series: prom_series,
            prometheus_samples_per_sec: prom_samples,
            services,
            collectors,
        }
    }

    pub async fn get_time_series(
        &self,
        req: GetTimeSeriesRequest,
    ) -> Result<GetTimeSeriesResponse, ConnectError> {
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs() as i64;

        let (window_secs, step_secs) = match TimeRange::try_from(req.range)
            .unwrap_or(TimeRange::Last6h)
        {
            TimeRange::Last1h => (3600, 30),
            TimeRange::Last6h | TimeRange::Unspecified => (6 * 3600, 120),
            TimeRange::Last24h => (24 * 3600, 300),
            TimeRange::Last7d => (7 * 86400, 1800),
            TimeRange::Last30d => (30 * 86400, 7200),
        };
        let start = now - window_secs;

        let specs: Vec<(&str, &str, &str, &str)> =
            match SeriesCategory::try_from(req.category).unwrap_or(SeriesCategory::Speedtest) {
                SeriesCategory::Speedtest | SeriesCategory::Unspecified => vec![
                    ("download", "Download", "Mbps", "speedtest_download_mbps"),
                    ("upload", "Upload", "Mbps", "speedtest_upload_mbps"),
                ],
                SeriesCategory::Cellular => vec![
                    ("rsrp", "RSRP", "dBm", "att_cellular_rsrp_dbm"),
                    ("sinr", "SINR", "dB", "att_cellular_sinr_db"),
                    ("rsrq", "RSRQ", "dB", "att_cellular_rsrq_db"),
                ],
                SeriesCategory::Throughput => vec![
                    (
                        "att_dl",
                        "AT&T Download",
                        "Mbps",
                        "rate(att_broadband_rx_bytes[2m]) * 8 / 1000000",
                    ),
                    (
                        "att_ul",
                        "AT&T Upload",
                        "Mbps",
                        "rate(att_broadband_tx_bytes[2m]) * 8 / 1000000",
                    ),
                ],
                SeriesCategory::Latency => vec![
                    (
                        "att_gw",
                        "AT&T Gateway",
                        "ms",
                        r#"network_probe_rtt_ms{target="att_gateway"}"#,
                    ),
                    (
                        "cf",
                        "Cloudflare 1.1.1.1",
                        "ms",
                        r#"network_probe_rtt_ms{target="cloudflare_dns"}"#,
                    ),
                    (
                        "goog",
                        "Google 8.8.8.8",
                        "ms",
                        r#"network_probe_rtt_ms{target="google_dns"}"#,
                    ),
                ],
                SeriesCategory::Drops => vec![
                    (
                        "tx_drops",
                        "AT&T TX Drops",
                        "pps",
                        "rate(att_broadband_tx_drops[2m])",
                    ),
                    (
                        "rx_drops",
                        "AT&T RX Drops",
                        "pps",
                        "rate(att_broadband_rx_drops[2m])",
                    ),
                ],
                SeriesCategory::WifiChurn => vec![
                    (
                        "assoc",
                        "Wi-Fi Assoc/Disassoc",
                        "/min",
                        "rate(deco_syslog_client_assoc_events_total[5m]) * 60",
                    ),
                    (
                        "disconn",
                        "Disconnects",
                        "/min",
                        "rate(deco_syslog_client_disconnects_total[5m]) * 60",
                    ),
                    (
                        "dhcp",
                        "DHCP Renewals",
                        "/min",
                        "rate(deco_syslog_dhcp_acks_total[5m]) * 60",
                    ),
                ],
                SeriesCategory::DecoResources => vec![
                    ("cpu", "Deco CPU", "%", "deco_cpu_usage_percent"),
                    ("mem", "Deco Memory", "%", "deco_memory_usage_percent"),
                ],
                SeriesCategory::HostResources => vec![
                    (
                        "cpu",
                        "macOS CPU",
                        "%",
                        r#"(1 - avg(rate(node_cpu_seconds_total{job="macos-host",mode="idle"}[2m]))) * 100"#,
                    ),
                    (
                        "mem",
                        "macOS Memory",
                        "%",
                        r#"((node_memory_active_bytes{job="macos-host"} + node_memory_wired_bytes{job="macos-host"} + node_memory_compressed_bytes{job="macos-host"}) / node_memory_total_bytes{job="macos-host"}) * 100"#,
                    ),
                    ("load", "Load 5m", "", r#"node_load5{job="macos-host"}"#),
                ],
                SeriesCategory::StorageQps => vec![
                    (
                        "thanos_qps",
                        "Thanos Query QPS",
                        "req/s",
                        r#"(sum(rate(http_requests_total{job="thanos",instance="thanos-query:9090"}[2m])) or vector(0)) + (sum(rate(grpc_server_handled_total{job="thanos",instance="thanos-query:9090",grpc_service="thanos.Query"}[2m])) or vector(0))"#,
                    ),
                    (
                        "minio_qps",
                        "MinIO S3 QPS",
                        "req/s",
                        "sum(rate(minio_s3_requests_total[2m]))",
                    ),
                ],
                SeriesCategory::BackhaulLink => vec![
                    (
                        "bh_6g_rx",
                        "6 GHz RX",
                        "Mbps",
                        r#"avg(deco_mesh_node_backhaul_rx_mbps{band="6GHz"})"#,
                    ),
                    (
                        "bh_6g_tx",
                        "6 GHz TX",
                        "Mbps",
                        r#"avg(deco_mesh_node_backhaul_tx_mbps{band="6GHz"})"#,
                    ),
                    (
                        "bh_5g_rx",
                        "5 GHz RX",
                        "Mbps",
                        r#"avg(deco_mesh_node_backhaul_rx_mbps{band="5GHz"})"#,
                    ),
                    (
                        "bh_5g_tx",
                        "5 GHz TX",
                        "Mbps",
                        r#"avg(deco_mesh_node_backhaul_tx_mbps{band="5GHz"})"#,
                    ),
                ],
                SeriesCategory::BackhaulTraffic => vec![
                    (
                        "sat_total",
                        "Total Backhaul",
                        "Mbps",
                        r#"sum(deco_mesh_node_traffic_down_mbps{role!="master"}) + sum(deco_mesh_node_traffic_up_mbps{role!="master"})"#,
                    ),
                    (
                        "sat_down",
                        "Satellite ↓",
                        "Mbps",
                        r#"sum(deco_mesh_node_traffic_down_mbps{role!="master"})"#,
                    ),
                    (
                        "sat_up",
                        "Satellite ↑",
                        "Mbps",
                        r#"sum(deco_mesh_node_traffic_up_mbps{role!="master"})"#,
                    ),
                ],
                SeriesCategory::BackhaulTotalCapacity => vec![
                    (
                        "bh_total_all",
                        "Combined (RX+TX)",
                        "Mbps",
                        "sum(deco_mesh_node_backhaul_rx_mbps) + sum(deco_mesh_node_backhaul_tx_mbps)",
                    ),
                    (
                        "bh_total_rx",
                        "Total RX (5G+6G)",
                        "Mbps",
                        "sum(deco_mesh_node_backhaul_rx_mbps)",
                    ),
                    (
                        "bh_total_tx",
                        "Total TX (5G+6G)",
                        "Mbps",
                        "sum(deco_mesh_node_backhaul_tx_mbps)",
                    ),
                ],
                SeriesCategory::ThanosBucket => vec![
                    (
                        "bucket_mb",
                        "Bucket Size",
                        "MB",
                        r#"minio_bucket_usage_total_bytes{bucket="thanos"} / 1048576"#,
                    ),
                    (
                        "bucket_objects",
                        "Bucket Objects",
                        "objs",
                        r#"minio_bucket_usage_object_total{bucket="thanos"}"#,
                    ),
                ],
                SeriesCategory::ThanosStoreBlocks => vec![
                    (
                        "store_blocks",
                        "Store Blocks Loaded",
                        "blocks",
                        "thanos_bucket_store_blocks_loaded",
                    ),
                    (
                        "compactor_halted",
                        "Compactor Halted",
                        "",
                        "thanos_compact_halted",
                    ),
                ],
                SeriesCategory::PrometheusHead => vec![
                    (
                        "head_series",
                        "Active Head Series",
                        "series",
                        "prometheus_tsdb_head_series",
                    ),
                    (
                        "samples_per_sec",
                        "Samples Appended",
                        "samples/s",
                        "sum(rate(prometheus_tsdb_head_samples_appended_total[2m]))",
                    ),
                ],
                SeriesCategory::ThanosQueryQps => vec![
                    (
                        "thanos_total_qps",
                        "Total Query QPS",
                        "qps",
                        r#"(sum(rate(http_requests_total{job="thanos",instance="thanos-query:9090"}[2m])) or vector(0)) + (sum(rate(grpc_server_handled_total{job="thanos",instance="thanos-query:9090",grpc_service="thanos.Query"}[2m])) or vector(0))"#,
                    ),
                    (
                        "thanos_grpc_qps",
                        "gRPC QPS",
                        "qps",
                        r#"sum(rate(grpc_server_handled_total{job="thanos",instance="thanos-query:9090",grpc_service="thanos.Query"}[2m])) or vector(0)"#,
                    ),
                    (
                        "thanos_http_qps",
                        "HTTP QPS",
                        "qps",
                        r#"sum(rate(http_requests_total{job="thanos",instance="thanos-query:9090"}[2m])) or vector(0)"#,
                    ),
                ],
                SeriesCategory::MinioS3Qps => vec![
                    (
                        "minio_s3_qps",
                        "Total S3 QPS",
                        "qps",
                        "sum(rate(minio_s3_requests_total[2m]))",
                    ),
                    (
                        "minio_err_qps",
                        "Error QPS",
                        "qps",
                        "(sum(rate(minio_s3_requests_errors_total[2m])) or vector(0)) + (sum(rate(minio_s3_requests_4xx_errors_total[2m])) or vector(0))",
                    ),
                ],
                SeriesCategory::MinioIo => vec![
                    (
                        "minio_out_kbps",
                        "Outbound (Read)",
                        "KB/s",
                        "sum(rate(minio_s3_traffic_sent_bytes[2m])) / 1024",
                    ),
                    (
                        "minio_in_kbps",
                        "Inbound (Write)",
                        "KB/s",
                        "sum(rate(minio_s3_traffic_received_bytes[2m])) / 1024",
                    ),
                ],
            };

        let futs: Vec<_> = specs
            .iter()
            .map(|(id, label, unit, expr)| async move {
                let res = self.thanos.query_range(expr, start, now, step_secs).await;
                let points = res
                    .ok()
                    .and_then(|mut v| v.pop())
                    .map(|rs| {
                        rs.points
                            .into_iter()
                            .map(|(ts, val)| DataPoint {
                                timestamp_unix: ts,
                                value: val,
                            })
                            .collect()
                    })
                    .unwrap_or_default();
                MetricSeries {
                    id: (*id).to_string(),
                    label: (*label).to_string(),
                    unit: (*unit).to_string(),
                    points,
                }
            })
            .collect();

        let series = futures::future::join_all(futs).await;
        Ok(GetTimeSeriesResponse { series })
    }

    pub async fn get_clients(
        &self,
        req: GetClientsRequest,
    ) -> Result<GetClientsResponse, ConnectError> {
        let (online_res, down_res, up_res, disc_res, band_res, down24_res, up24_res) = tokio::join!(
            self.thanos.query_instant("deco_client_online"),
            self.thanos.query_instant("deco_client_down_kbps"),
            self.thanos.query_instant("deco_client_up_kbps"),
            self.thanos.query_instant(
                r#"round(increase(deco_client_flaps_total{reason="disconnect"}[1h]))"#
            ),
            self.thanos.query_instant(
                r#"round(increase(deco_client_flaps_total{reason="band_change"}[1h]))"#
            ),
            // Deco speeds are Kbps (1 Kbps = 125 bytes/s); 1m subquery integrates cleanly across any scrape interval
            self.thanos.query_instant(
                "sum by (mac) (sum_over_time(deco_client_down_kbps[24h:1m]) * 60 * 125)"
            ),
            self.thanos.query_instant(
                "sum by (mac) (sum_over_time(deco_client_up_kbps[24h:1m]) * 60 * 125)"
            ),
        );

        let mut down_map: HashMap<String, f64> = HashMap::new();
        for s in down_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                down_map.insert(mac.clone(), s.value);
            }
        }
        let mut up_map: HashMap<String, f64> = HashMap::new();
        for s in up_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                up_map.insert(mac.clone(), s.value);
            }
        }
        let mut disc_map: HashMap<String, f64> = HashMap::new();
        for s in disc_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                disc_map.insert(mac.clone(), s.value);
            }
        }
        let mut band_map: HashMap<String, f64> = HashMap::new();
        for s in band_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                band_map.insert(mac.clone(), s.value);
            }
        }
        let mut down24_map: HashMap<String, f64> = HashMap::new();
        for s in down24_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                down24_map.insert(mac.clone(), s.value);
            }
        }
        let mut up24_map: HashMap<String, f64> = HashMap::new();
        for s in up24_res.unwrap_or_default() {
            if let Some(mac) = s.metric.get("mac") {
                up24_map.insert(mac.clone(), s.value);
            }
        }

        // Deduplicate by MAC, preferring online=1 entries if a client recently switched bands
        let mut by_mac: HashMap<String, ConnectedClient> = HashMap::new();
        for s in online_res.unwrap_or_default() {
            let mac = s.metric.get("mac").cloned().unwrap_or_default();
            if mac.is_empty() {
                continue;
            }
            let online = s.value >= 0.5;
            if let Some(existing) = by_mac.get(&mac) {
                if existing.online && !online {
                    continue;
                }
            }
            let client = ConnectedClient {
                name: s.metric.get("name").cloned().unwrap_or_else(|| mac.clone()),
                mac: mac.clone(),
                ip: s.metric.get("ip").cloned().unwrap_or_default(),
                connection: s.metric.get("connection").cloned().unwrap_or_default(),
                client_type: s.metric.get("client_type").cloned().unwrap_or_default(),
                online,
                down_kbps: if online {
                    down_map.get(&mac).copied().unwrap_or(0.0)
                } else {
                    0.0
                },
                up_kbps: if online {
                    up_map.get(&mac).copied().unwrap_or(0.0)
                } else {
                    0.0
                },
                disconnects_1h: disc_map.get(&mac).copied().unwrap_or(0.0),
                band_switches_1h: band_map.get(&mac).copied().unwrap_or(0.0),
                down_bytes_24h: down24_map.get(&mac).copied().unwrap_or(0.0),
                up_bytes_24h: up24_map.get(&mac).copied().unwrap_or(0.0),
            };
            by_mac.insert(mac, client);
        }

        let band_filter = req.band_filter.trim().to_lowercase();
        let search = req.search.trim().to_lowercase();

        let mut clients: Vec<ConnectedClient> = by_mac
            .into_values()
            .filter(|c| {
                if !band_filter.is_empty()
                    && band_filter != "all"
                    && c.connection.to_lowercase() != band_filter
                {
                    return false;
                }
                if !search.is_empty() {
                    let hay = format!(
                        "{} {} {} {}",
                        c.name.to_lowercase(),
                        c.ip.to_lowercase(),
                        c.mac.to_lowercase(),
                        c.client_type.to_lowercase()
                    );
                    if !hay.contains(&search) {
                        return false;
                    }
                }
                true
            })
            .collect();

        clients.sort_by(|a, b| {
            b.online
                .cmp(&a.online)
                .then_with(|| (b.down_kbps + b.up_kbps).total_cmp(&(a.down_kbps + a.up_kbps)))
                .then_with(|| a.name.to_lowercase().cmp(&b.name.to_lowercase()))
        });

        Ok(GetClientsResponse { clients })
    }

    pub async fn get_client_history(
        &self,
        req: GetClientHistoryRequest,
    ) -> Result<GetClientHistoryResponse, ConnectError> {
        let mac = req.mac.trim().to_string();
        if mac.is_empty()
            || mac.len() > 32
            || !mac
                .chars()
                .all(|c| c.is_ascii_hexdigit() || c == ':' || c == '-')
        {
            return Err(ConnectError::invalid_argument("invalid client MAC address"));
        }

        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs() as i64;

        let (window_secs, step_secs, range_expr) = match TimeRange::try_from(req.range)
            .unwrap_or(TimeRange::Last24h)
        {
            TimeRange::Last1h => (3600, 30, "1h"),
            TimeRange::Last6h => (6 * 3600, 120, "6h"),
            TimeRange::Last24h | TimeRange::Unspecified => (24 * 3600, 300, "24h"),
            TimeRange::Last7d => (7 * 86400, 1800, "7d"),
            TimeRange::Last30d => (30 * 86400, 7200, "30d"),
        };
        let start = now - window_secs;

        let q_down = format!(r#"sum(deco_client_down_kbps{{mac="{mac}"}})"#);
        let q_up = format!(r#"sum(deco_client_up_kbps{{mac="{mac}"}})"#);
        let q_online = format!(r#"max(deco_client_online{{mac="{mac}"}})"#);
        let q_disc = format!(
            r#"sum(increase(deco_client_flaps_total{{mac="{mac}",reason="disconnect"}}[{range_expr}]))"#
        );
        let q_band = format!(
            r#"sum(increase(deco_client_flaps_total{{mac="{mac}",reason="band_change"}}[{range_expr}]))"#
        );
        let q_meta = format!(r#"deco_client_online{{mac="{mac}"}}"#);
        let q_now_down = format!(r#"sum(deco_client_down_kbps{{mac="{mac}"}})"#);
        let q_now_up = format!(r#"sum(deco_client_up_kbps{{mac="{mac}"}})"#);

        let (down_res, up_res, online_res, disc_val, band_val, meta_res, now_down, now_up) =
            tokio::join!(
                self.thanos.query_range(&q_down, start, now, step_secs),
                self.thanos.query_range(&q_up, start, now, step_secs),
                self.thanos.query_range(&q_online, start, now, step_secs),
                self.thanos.query_scalar(&q_disc),
                self.thanos.query_scalar(&q_band),
                self.thanos.query_instant(&q_meta),
                self.thanos.query_scalar(&q_now_down),
                self.thanos.query_scalar(&q_now_up),
            );

        let down_pts = down_res
            .ok()
            .and_then(|mut v| v.pop())
            .map(|rs| rs.points)
            .unwrap_or_default();
        let up_pts = up_res
            .ok()
            .and_then(|mut v| v.pop())
            .map(|rs| rs.points)
            .unwrap_or_default();
        let online_pts = online_res
            .ok()
            .and_then(|mut v| v.pop())
            .map(|rs| rs.points)
            .unwrap_or_default();

        // Build aligned timestamps for cumulative data integration (Kbps * 125 bytes/s * step_secs)
        let mut down_by_ts: HashMap<i64, f64> = HashMap::new();
        let mut up_by_ts: HashMap<i64, f64> = HashMap::new();
        let mut all_ts: Vec<i64> = Vec::new();
        for &(ts, val) in &down_pts {
            down_by_ts.insert(ts, val.max(0.0));
            all_ts.push(ts);
        }
        for &(ts, val) in &up_pts {
            up_by_ts.insert(ts, val.max(0.0));
            if !down_by_ts.contains_key(&ts) {
                all_ts.push(ts);
            }
        }
        all_ts.sort_unstable();
        all_ts.dedup();

        let mut total_down_bytes = 0.0_f64;
        let mut total_up_bytes = 0.0_f64;
        let mut peak_down_kbps = 0.0_f64;
        let mut peak_up_kbps = 0.0_f64;
        let mut sum_down_kbps = 0.0_f64;
        let mut sum_up_kbps = 0.0_f64;

        let mut cum_down_bytes_pts: Vec<(i64, f64)> = Vec::with_capacity(all_ts.len());
        let mut cum_up_bytes_pts: Vec<(i64, f64)> = Vec::with_capacity(all_ts.len());
        let mut cum_total_bytes_pts: Vec<(i64, f64)> = Vec::with_capacity(all_ts.len());

        let mut prev_ts: Option<i64> = None;
        for &ts in &all_ts {
            let d = down_by_ts.get(&ts).copied().unwrap_or(0.0);
            let u = up_by_ts.get(&ts).copied().unwrap_or(0.0);
            if d > peak_down_kbps {
                peak_down_kbps = d;
            }
            if u > peak_up_kbps {
                peak_up_kbps = u;
            }
            sum_down_kbps += d;
            sum_up_kbps += u;

            let dt = match prev_ts {
                Some(p) => (ts - p).clamp(1, step_secs * 2) as f64,
                None => step_secs as f64,
            };
            prev_ts = Some(ts);

            total_down_bytes += d * 125.0 * dt;
            total_up_bytes += u * 125.0 * dt;

            cum_down_bytes_pts.push((ts, total_down_bytes));
            cum_up_bytes_pts.push((ts, total_up_bytes));
            cum_total_bytes_pts.push((ts, total_down_bytes + total_up_bytes));
        }

        let n_samples = all_ts.len().max(1) as f64;
        let avg_down_kbps = sum_down_kbps / n_samples;
        let avg_up_kbps = sum_up_kbps / n_samples;

        let uptime_percent = if online_pts.is_empty() {
            0.0
        } else {
            let up_count = online_pts.iter().filter(|(_, v)| *v >= 0.5).count() as f64;
            (up_count / online_pts.len() as f64) * 100.0
        };

        // Choose GB if total >= 2 GiB, otherwise MB
        let total_bytes = total_down_bytes + total_up_bytes;
        let (data_unit, data_div) = if total_bytes >= 2.0 * 1024.0 * 1024.0 * 1024.0 {
            ("GB", 1024.0 * 1024.0 * 1024.0)
        } else {
            ("MB", 1024.0 * 1024.0)
        };

        let bandwidth_series = vec![
            MetricSeries {
                id: "down_mbps".to_string(),
                label: "Download".to_string(),
                unit: "Mbps".to_string(),
                points: down_pts
                    .into_iter()
                    .map(|(ts, v)| DataPoint {
                        timestamp_unix: ts,
                        value: v / 1000.0,
                    })
                    .collect(),
            },
            MetricSeries {
                id: "up_mbps".to_string(),
                label: "Upload".to_string(),
                unit: "Mbps".to_string(),
                points: up_pts
                    .into_iter()
                    .map(|(ts, v)| DataPoint {
                        timestamp_unix: ts,
                        value: v / 1000.0,
                    })
                    .collect(),
            },
        ];

        let data_usage_series = vec![
            MetricSeries {
                id: "total_data".to_string(),
                label: "Total".to_string(),
                unit: data_unit.to_string(),
                points: cum_total_bytes_pts
                    .into_iter()
                    .map(|(ts, b)| DataPoint {
                        timestamp_unix: ts,
                        value: b / data_div,
                    })
                    .collect(),
            },
            MetricSeries {
                id: "down_data".to_string(),
                label: "Download".to_string(),
                unit: data_unit.to_string(),
                points: cum_down_bytes_pts
                    .into_iter()
                    .map(|(ts, b)| DataPoint {
                        timestamp_unix: ts,
                        value: b / data_div,
                    })
                    .collect(),
            },
            MetricSeries {
                id: "up_data".to_string(),
                label: "Upload".to_string(),
                unit: data_unit.to_string(),
                points: cum_up_bytes_pts
                    .into_iter()
                    .map(|(ts, b)| DataPoint {
                        timestamp_unix: ts,
                        value: b / data_div,
                    })
                    .collect(),
            },
        ];

        // Pick latest metadata sample (prefer online=1)
        let meta_list = meta_res.unwrap_or_default();
        let best_meta = meta_list
            .iter()
            .find(|s| s.value >= 0.5)
            .or_else(|| meta_list.first());
        let client = ConnectedClient {
            name: best_meta
                .and_then(|s| s.metric.get("name").cloned())
                .unwrap_or_else(|| mac.clone()),
            mac: mac.clone(),
            ip: best_meta
                .and_then(|s| s.metric.get("ip").cloned())
                .unwrap_or_default(),
            connection: best_meta
                .and_then(|s| s.metric.get("connection").cloned())
                .unwrap_or_default(),
            client_type: best_meta
                .and_then(|s| s.metric.get("client_type").cloned())
                .unwrap_or_default(),
            online: best_meta.map(|s| s.value >= 0.5).unwrap_or(false),
            down_kbps: now_down,
            up_kbps: now_up,
            disconnects_1h: disc_val.round(),
            band_switches_1h: band_val.round(),
            down_bytes_24h: total_down_bytes,
            up_bytes_24h: total_up_bytes,
        };

        Ok(GetClientHistoryResponse {
            client: Some(client),
            total_download_bytes: total_down_bytes,
            total_upload_bytes: total_up_bytes,
            avg_down_kbps,
            avg_up_kbps,
            peak_down_kbps,
            peak_up_kbps,
            uptime_percent,
            disconnects_in_range: disc_val.round(),
            band_switches_in_range: band_val.round(),
            bandwidth_series,
            data_usage_series,
        })
    }

    pub async fn trigger_speedtest(
        &self,
        _req: TriggerSpeedtestRequest,
    ) -> Result<TriggerSpeedtestResponse, ConnectError> {
        let url = format!("{}/api/v1/speedtest/trigger", self.collector_url);
        let resp = self
            .collector_http
            .post(&url)
            .send()
            .await
            .map_err(|e| ConnectError::unavailable(format!("collector unreachable: {e}")))?;

        if !resp.status().is_success() {
            let status = resp.status();
            let text = resp.text().await.unwrap_or_default();
            return Err(ConnectError::unavailable(format!(
                "collector returned {status}: {text}"
            )));
        }

        let parsed: CollectorSpeedtestResp = resp
            .json()
            .await
            .map_err(|e| ConnectError::internal(format!("invalid collector response: {e}")))?;

        Ok(TriggerSpeedtestResponse {
            already_running: parsed.already_running,
            result: Some(SpeedtestSnapshot {
                download_mbps: parsed.download_mbps,
                upload_mbps: parsed.upload_mbps,
                ping_ms: parsed.ping_ms,
                ping_jitter_ms: parsed.ping_jitter_ms,
                download_latency_ms: parsed.download_latency_ms,
                upload_latency_ms: parsed.upload_latency_ms,
                last_run_unix: parsed.last_run_unix,
                ok: parsed.ok,
            }),
        })
    }
}

fn describe_service(job: &str, instance: &str) -> (u8, String, String, String, String) {
    match job {
        "web-monitor" => (
            10,
            "Web Monitor".to_string(),
            "Applications".to_string(),
            "Rust ConnectRPC + React UI".to_string(),
            instance.to_string(),
        ),
        "collector" => (
            11,
            "Metrics Collector".to_string(),
            "Applications".to_string(),
            "AT&T, Deco & Speedtest scraper".to_string(),
            instance.to_string(),
        ),
        "grafana" => (
            12,
            "Grafana".to_string(),
            "Applications".to_string(),
            "Dashboards & visual telemetry".to_string(),
            instance.to_string(),
        ),
        "otel-collector" => (
            20,
            "OTel Collector".to_string(),
            "Metrics & Thanos".to_string(),
            "OTLP metrics pipeline".to_string(),
            instance.to_string(),
        ),
        "prometheus" => (
            21,
            "Prometheus".to_string(),
            "Metrics & Thanos".to_string(),
            "7-day local TSDB".to_string(),
            "prometheus:9090".to_string(),
        ),
        "thanos" => {
            if instance.starts_with("thanos-query") {
                (
                    30,
                    "Thanos Query".to_string(),
                    "Metrics & Thanos".to_string(),
                    "Unified PromQL engine".to_string(),
                    instance.to_string(),
                )
            } else if instance.starts_with("thanos-sidecar") {
                (
                    31,
                    "Thanos Sidecar".to_string(),
                    "Metrics & Thanos".to_string(),
                    "TSDB block uploader".to_string(),
                    instance.to_string(),
                )
            } else if instance.starts_with("thanos-store") {
                (
                    32,
                    "Thanos Store".to_string(),
                    "Metrics & Thanos".to_string(),
                    "Historical S3 block reader".to_string(),
                    instance.to_string(),
                )
            } else if instance.starts_with("thanos-compactor") {
                (
                    33,
                    "Thanos Compactor".to_string(),
                    "Metrics & Thanos".to_string(),
                    "5m & 1h downsampler".to_string(),
                    instance.to_string(),
                )
            } else {
                (
                    39,
                    format!("Thanos ({instance})"),
                    "Metrics & Thanos".to_string(),
                    "Thanos component".to_string(),
                    instance.to_string(),
                )
            }
        }
        "macos-host" => (
            91,
            "macOS Node Exporter".to_string(),
            "Host & Storage".to_string(),
            "joshuatree CPU, RAM & disk metrics".to_string(),
            "joshuatree:9100".to_string(),
        ),
        _ => (
            99,
            job.to_string(),
            "Other".to_string(),
            String::new(),
            instance.to_string(),
        ),
    }
}

fn mac_band_key(s: &InstantSample) -> (String, String) {
    (
        s.metric.get("mac").cloned().unwrap_or_default(),
        s.metric.get("band").cloned().unwrap_or_default(),
    )
}

fn compute_health(
    cellular: &CellularSnapshot,
    deco: &DecoSnapshot,
    net: &NetworkHealthSnapshot,
    host: &HostSnapshot,
    storage: &StorageSnapshot,
) -> HealthSummary {
    let mut alerts = Vec::new();

    let internet_ok = deco.wan_online && net.probes.iter().all(|p| p.up && p.loss_percent < 25.0);
    if !deco.wan_online {
        alerts.push("Deco WAN is offline".to_string());
    }
    for p in &net.probes {
        if !p.up {
            alerts.push(format!("Probe {} is unreachable", p.target));
        } else if p.loss_percent >= 25.0 {
            alerts.push(format!("Probe {} packet loss {:.0}%", p.target, p.loss_percent));
        }
    }

    let cellular_ok = cellular.broadband_up && cellular.ran_mode > 0 && cellular.rsrp_dbm > -115.0;
    if !cellular.broadband_up {
        alerts.push("AT&T broadband connection is down".to_string());
    } else if cellular.errors_per_sec > 1.0 {
        alerts.push(format!("AT&T broadband errors ({:.1}/s)", cellular.errors_per_sec));
    } else if cellular.tx_drops_per_sec > 100.0 {
        alerts.push(format!("Very high AT&T TX drops ({:.1}/s)", cellular.tx_drops_per_sec));
    }

    let mesh_ok = deco.nodes_total > 0 && deco.nodes_online == deco.nodes_total;
    if deco.nodes_total > 0 && deco.nodes_online < deco.nodes_total {
        alerts.push(format!(
            "Mesh node offline ({}/{})",
            deco.nodes_online, deco.nodes_total
        ));
    }

    let ssd_gb = host.ssd_avail_bytes / 1_000_000_000.0;
    let host_ok = host.cpu_percent < 90.0 && host.memory_percent < 92.0 && ssd_gb > 10.0;
    if host.ssd_total_bytes > 0.0 && ssd_gb <= 10.0 {
        alerts.push(format!("joshuatree SSD low ({:.1} GB free)", ssd_gb));
    }

    let down_services: Vec<&str> = storage
        .services
        .iter()
        .filter(|s| !s.up)
        .map(|s| {
            if s.display_name.is_empty() {
                s.job.as_str()
            } else {
                s.display_name.as_str()
            }
        })
        .collect();
    let storage_ok = storage.minio_healthy && !storage.compactor_halted && down_services.is_empty();
    if !storage.minio_healthy {
        alerts.push("MinIO cluster unhealthy".to_string());
    }
    if storage.compactor_halted {
        alerts.push("Thanos Compactor halted".to_string());
    }
    if !down_services.is_empty() {
        alerts.push(format!("Services down: {}", down_services.join(", ")));
    }

    let overall_status = if !internet_ok || !cellular.broadband_up {
        "critical"
    } else if !alerts.is_empty() || !cellular_ok || !mesh_ok || !host_ok || !storage_ok {
        "degraded"
    } else {
        "healthy"
    }
    .to_string();

    HealthSummary {
        overall_status,
        internet_ok,
        cellular_ok,
        mesh_ok,
        host_ok,
        storage_ok,
        alerts,
    }
}
