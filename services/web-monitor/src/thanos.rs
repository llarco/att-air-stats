use std::collections::HashMap;
use std::time::Duration;

use serde::Deserialize;

#[derive(Clone)]
pub struct ThanosClient {
    base_url: String,
    http: reqwest::Client,
}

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

#[derive(Deserialize)]
struct PromResponse<T> {
    status: String,
    data: Option<PromData<T>>,
}

#[derive(Deserialize)]
struct PromData<T> {
    result: Vec<T>,
}

#[derive(Deserialize)]
struct RawInstant {
    metric: HashMap<String, String>,
    value: (f64, String),
}

#[derive(Deserialize)]
struct RawRange {
    metric: HashMap<String, String>,
    values: Vec<(f64, String)>,
}

impl ThanosClient {
    pub fn new(base_url: String) -> Self {
        let http = reqwest::Client::builder()
            .timeout(Duration::from_secs(10))
            .build()
            .expect("failed to build reqwest client");
        Self {
            base_url: base_url.trim_end_matches('/').to_string(),
            http,
        }
    }

    pub async fn query_instant(&self, expr: &str) -> Result<Vec<InstantSample>, String> {
        let url = format!(
            "{}/api/v1/query?query={}",
            self.base_url,
            urlencoding::encode(expr)
        );
        let resp = self
            .http
            .get(&url)
            .send()
            .await
            .map_err(|e| format!("thanos query failed: {e}"))?;
        let parsed: PromResponse<RawInstant> = resp
            .json()
            .await
            .map_err(|e| format!("thanos JSON parse failed: {e}"))?;
        if parsed.status != "success" {
            return Err(format!("thanos query status={}", parsed.status));
        }
        let samples = parsed
            .data
            .map(|d| d.result)
            .unwrap_or_default()
            .into_iter()
            .filter_map(|r| {
                let v = r.value.1.parse::<f64>().ok()?;
                if v.is_nan() || v.is_infinite() {
                    return None;
                }
                Some(InstantSample {
                    metric: r.metric,
                    value: v,
                })
            })
            .collect();
        Ok(samples)
    }

    pub async fn query_scalar(&self, expr: &str) -> f64 {
        self.query_instant(expr)
            .await
            .ok()
            .and_then(|v| v.first().map(|s| s.value))
            .unwrap_or(0.0)
    }

    pub async fn query_range(
        &self,
        expr: &str,
        start: i64,
        end: i64,
        step_secs: i64,
    ) -> Result<Vec<RangeSeries>, String> {
        let url = format!(
            "{}/api/v1/query_range?query={}&start={}&end={}&step={}",
            self.base_url,
            urlencoding::encode(expr),
            start,
            end,
            step_secs
        );
        let resp = self
            .http
            .get(&url)
            .send()
            .await
            .map_err(|e| format!("thanos range query failed: {e}"))?;
        let parsed: PromResponse<RawRange> = resp
            .json()
            .await
            .map_err(|e| format!("thanos range JSON parse failed: {e}"))?;
        if parsed.status != "success" {
            return Err(format!("thanos range status={}", parsed.status));
        }
        let out = parsed
            .data
            .map(|d| d.result)
            .unwrap_or_default()
            .into_iter()
            .map(|r| {
                let points = r
                    .values
                    .into_iter()
                    .filter_map(|(ts, val_s)| {
                        let v = val_s.parse::<f64>().ok()?;
                        if v.is_nan() || v.is_infinite() {
                            return None;
                        }
                        Some((ts as i64, v))
                    })
                    .collect();
                RangeSeries {
                    metric: r.metric,
                    points,
                }
            })
            .collect();
        Ok(out)
    }
}
