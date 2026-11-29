use std::collections::HashMap;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use thanos_query_proto::thanos::{
    query_client::QueryClient, query_range_response, query_response, EngineType,
    QueryRangeRequest, QueryRequest,
};
use tonic::transport::{Channel, Endpoint};

#[derive(Debug, Clone)]
pub struct InstantSample {
    pub metric: HashMap<String, String>,
    pub value: f64,
}

#[derive(Debug, Clone)]
pub struct RangeSeries {
    #[allow(dead_code)]
    pub metric: HashMap<String, String>,
    pub points: Vec<(i64, f64)>,
}

/// Native gRPC client for Thanos Query (`thanos.Query` on port 10901).
#[derive(Clone)]
pub struct ThanosClient {
    channel: Channel,
}

impl ThanosClient {
    pub fn new(grpc_url: String) -> Self {
        let addr = grpc_url.trim_end_matches('/').to_string();
        let endpoint = Endpoint::from_shared(addr)
            .expect("invalid THANOS_URL gRPC endpoint")
            .connect_timeout(Duration::from_secs(5))
            .timeout(Duration::from_secs(15))
            .tcp_keepalive(Some(Duration::from_secs(30)));
        let channel = endpoint.connect_lazy();
        Self { channel }
    }

    pub async fn query_instant(&self, expr: &str) -> Result<Vec<InstantSample>, String> {
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs() as i64;

        let req = QueryRequest {
            query: expr.to_string(),
            time_seconds: now,
            timeout_seconds: 10,
            max_resolution_seconds: 0,
            replica_labels: vec!["replica".to_string()],
            enable_dedup: true,
            enable_partial_response: true,
            skip_chunks: false,
            lookback_delta_seconds: 0,
            engine: EngineType::Default as i32,
        };

        let mut client = QueryClient::new(self.channel.clone());
        let mut stream = client
            .query(req)
            .await
            .map_err(|e| format!("thanos gRPC query failed: {e}"))?
            .into_inner();

        let mut out = Vec::new();
        while let Some(msg) = stream
            .message()
            .await
            .map_err(|e| format!("thanos gRPC query stream failed: {e}"))?
        {
            if let Some(query_response::Result::Timeseries(ts)) = msg.result {
                if let Some(sample) = ts.samples.last() {
                    if sample.value.is_finite() {
                        let metric: HashMap<String, String> = ts
                            .labels
                            .into_iter()
                            .map(|l| (l.name, l.value))
                            .collect();
                        out.push(InstantSample {
                            metric,
                            value: sample.value,
                        });
                    }
                }
            }
        }
        Ok(out)
    }

    pub async fn query_scalar(&self, expr: &str) -> f64 {
        match self.query_instant(expr).await {
            Ok(v) => v.first().map(|s| s.value).unwrap_or(0.0),
            Err(_) => 0.0,
        }
    }

    pub async fn query_range(
        &self,
        expr: &str,
        start: i64,
        end: i64,
        step_secs: i64,
    ) -> Result<Vec<RangeSeries>, String> {
        let max_res = if step_secs >= 3600 {
            3600
        } else if step_secs >= 300 {
            300
        } else {
            0
        };

        let req = QueryRangeRequest {
            query: expr.to_string(),
            start_time_seconds: start,
            end_time_seconds: end,
            interval_seconds: step_secs,
            timeout_seconds: 15,
            max_resolution_seconds: max_res,
            replica_labels: vec!["replica".to_string()],
            enable_dedup: true,
            enable_partial_response: true,
            skip_chunks: false,
            lookback_delta_seconds: 0,
            engine: EngineType::Default as i32,
        };

        let mut client = QueryClient::new(self.channel.clone());
        let mut stream = client
            .query_range(req)
            .await
            .map_err(|e| format!("thanos gRPC query_range failed: {e}"))?
            .into_inner();

        let mut out = Vec::new();
        while let Some(msg) = stream
            .message()
            .await
            .map_err(|e| format!("thanos gRPC query_range stream failed: {e}"))?
        {
            if let Some(query_range_response::Result::Timeseries(ts)) = msg.result {
                let metric: HashMap<String, String> = ts
                    .labels
                    .into_iter()
                    .map(|l| (l.name, l.value))
                    .collect();
                let points: Vec<(i64, f64)> = ts
                    .samples
                    .into_iter()
                    .filter(|s| s.value.is_finite())
                    .map(|s| (s.timestamp / 1000, s.value))
                    .collect();
                out.push(RangeSeries { metric, points });
            }
        }
        Ok(out)
    }
}
