mod connect;
mod service;
mod thanos;

use std::env;
use std::net::SocketAddr;
use std::path::PathBuf;
use std::sync::Arc;

use axum::{
    body::Bytes,
    extract::State,
    http::{header, HeaderMap, StatusCode},
    response::{IntoResponse, Response},
    routing::{get, post},
    Router,
};
use tower_http::{
    compression::CompressionLayer,
    cors::{Any, CorsLayer},
    services::ServeDir,
    trace::TraceLayer,
};
use tracing::info;

use crate::connect::handle_unary;
use crate::service::MonitoringServiceImpl;

#[derive(Clone)]
struct AppState {
    svc: Arc<MonitoringServiceImpl>,
    index_html: Arc<String>,
}

async fn rpc_get_overview(
    State(state): State<AppState>,
    headers: HeaderMap,
    body: Bytes,
) -> Response {
    handle_unary(headers, body, |req| async move {
        state.svc.get_overview(req).await
    })
    .await
}

async fn rpc_get_time_series(
    State(state): State<AppState>,
    headers: HeaderMap,
    body: Bytes,
) -> Response {
    handle_unary(headers, body, |req| async move {
        state.svc.get_time_series(req).await
    })
    .await
}

async fn rpc_get_clients(
    State(state): State<AppState>,
    headers: HeaderMap,
    body: Bytes,
) -> Response {
    handle_unary(headers, body, |req| async move {
        state.svc.get_clients(req).await
    })
    .await
}

async fn rpc_get_client_history(
    State(state): State<AppState>,
    headers: HeaderMap,
    body: Bytes,
) -> Response {
    handle_unary(headers, body, |req| async move {
        state.svc.get_client_history(req).await
    })
    .await
}

async fn rpc_trigger_speedtest(
    State(state): State<AppState>,
    headers: HeaderMap,
    body: Bytes,
) -> Response {
    handle_unary(headers, body, |req| async move {
        state.svc.trigger_speedtest(req).await
    })
    .await
}

async fn healthz() -> &'static str {
    "OK"
}

async fn metrics() -> Response {
    let rss_bytes: u64 = std::fs::read_to_string("/proc/self/statm")
        .ok()
        .and_then(|s| s.split_whitespace().nth(1).and_then(|v| v.parse::<u64>().ok()))
        .map(|pages| pages * 4096)
        .unwrap_or(0);

    let cpu_seconds: f64 = std::fs::read_to_string("/proc/self/stat")
        .ok()
        .and_then(|s| {
            let after = s.rsplit_once(')')?.1;
            let mut it = after.split_whitespace();
            let utime: f64 = it.nth(11)?.parse().ok()?;
            let stime: f64 = it.next()?.parse().ok()?;
            Some((utime + stime) / 100.0)
        })
        .unwrap_or(0.0);

    let body = format!(
        "# HELP process_resident_memory_bytes Resident memory size in bytes.\n\
         # TYPE process_resident_memory_bytes gauge\n\
         process_resident_memory_bytes {rss_bytes}\n\
         # HELP process_cpu_seconds_total Total user and system CPU time spent in seconds.\n\
         # TYPE process_cpu_seconds_total counter\n\
         process_cpu_seconds_total {cpu_seconds:.6}\n"
    );

    (
        StatusCode::OK,
        [(header::CONTENT_TYPE, "text/plain; version=0.0.4; charset=utf-8")],
        body,
    )
        .into_response()
}

async fn serve_index(State(state): State<AppState>) -> Response {
    (
        StatusCode::OK,
        [
            (header::CONTENT_TYPE, "text/html; charset=utf-8"),
            (header::CACHE_CONTROL, "no-cache, no-store, must-revalidate"),
        ],
        state.index_html.as_str().to_owned(),
    )
        .into_response()
}

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| "web_monitor=info,tower_http=info".into()),
        )
        .init();

    let port: u16 = env::var("PORT")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(8080);
    let thanos_url =
        env::var("THANOS_URL").unwrap_or_else(|_| "http://thanos-query:10901".to_string());
    let collector_url =
        env::var("COLLECTOR_URL").unwrap_or_else(|_| "http://collector:8080".to_string());
    let static_dir = PathBuf::from(
        env::var("STATIC_DIR").unwrap_or_else(|_| "/app/static".to_string()),
    );

    info!(
        "Starting web-monitor on :{} (thanos={}, collector={}, static={})",
        port,
        thanos_url,
        collector_url,
        static_dir.display()
    );

    let index_path = static_dir.join("index.html");
    let index_html = std::fs::read_to_string(&index_path).unwrap_or_else(|e| {
        panic!("failed to read {}: {}", index_path.display(), e);
    });

    let state = AppState {
        svc: Arc::new(MonitoringServiceImpl::new(thanos_url, collector_url)),
        index_html: Arc::new(index_html),
    };

    let assets_service = ServeDir::new(static_dir.join("assets"));

    let cors = CorsLayer::new()
        .allow_origin(Any)
        .allow_methods(Any)
        .allow_headers(Any);

    let app = Router::new()
        .route("/healthz", get(healthz))
        .route("/metrics", get(metrics))
        .route("/", get(serve_index))
        .route("/index.html", get(serve_index))
        .route(
            "/monitoring.v1.MonitoringService/GetOverview",
            post(rpc_get_overview),
        )
        .route(
            "/monitoring.v1.MonitoringService/GetTimeSeries",
            post(rpc_get_time_series),
        )
        .route(
            "/monitoring.v1.MonitoringService/GetClients",
            post(rpc_get_clients),
        )
        .route(
            "/monitoring.v1.MonitoringService/GetClientHistory",
            post(rpc_get_client_history),
        )
        .route(
            "/monitoring.v1.MonitoringService/TriggerSpeedtest",
            post(rpc_trigger_speedtest),
        )
        .nest_service("/assets", assets_service)
        .fallback(get(serve_index))
        .with_state(state)
        .layer(CompressionLayer::new())
        .layer(cors)
        .layer(TraceLayer::new_for_http());

    let addr = SocketAddr::from(([0, 0, 0, 0], port));
    let listener = tokio::net::TcpListener::bind(addr)
        .await
        .expect("failed to bind TCP listener");

    axum::serve(listener, app)
        .with_graceful_shutdown(shutdown_signal())
        .await
        .expect("server error");
}

async fn shutdown_signal() {
    let ctrl_c = async {
        tokio::signal::ctrl_c()
            .await
            .expect("failed to install Ctrl+C handler");
    };

    #[cfg(unix)]
    let terminate = async {
        tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
            .expect("failed to install SIGTERM handler")
            .recv()
            .await;
    };

    #[cfg(not(unix))]
    let terminate = std::future::pending::<()>();

    tokio::select! {
        _ = ctrl_c => {},
        _ = terminate => {},
    }
    info!("Shutting down web-monitor gracefully...");
}
