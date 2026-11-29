use axum::{
    body::Bytes,
    http::{header, HeaderMap, StatusCode},
    response::{IntoResponse, Response},
};
use prost::Message;
use serde::Serialize;

const CONTENT_TYPE_PROTO: &str = "application/proto";
const CONTENT_TYPE_CONNECT_PROTO: &str = "application/connect+proto";

#[derive(Debug)]
pub struct ConnectError {
    pub code: &'static str,
    pub status: StatusCode,
    pub message: String,
}

impl ConnectError {
    pub fn invalid_argument(msg: impl Into<String>) -> Self {
        Self {
            code: "invalid_argument",
            status: StatusCode::BAD_REQUEST,
            message: msg.into(),
        }
    }

    pub fn unavailable(msg: impl Into<String>) -> Self {
        Self {
            code: "unavailable",
            status: StatusCode::BAD_GATEWAY,
            message: msg.into(),
        }
    }

    pub fn internal(msg: impl Into<String>) -> Self {
        Self {
            code: "internal",
            status: StatusCode::INTERNAL_SERVER_ERROR,
            message: msg.into(),
        }
    }
}

#[derive(Serialize)]
struct ConnectErrorBody<'a> {
    code: &'a str,
    message: &'a str,
}

impl IntoResponse for ConnectError {
    fn into_response(self) -> Response {
        let body = serde_json::to_vec(&ConnectErrorBody {
            code: self.code,
            message: &self.message,
        })
        .unwrap_or_else(|_| b"{\"code\":\"internal\",\"message\":\"encoding error\"}".to_vec());

        (
            self.status,
            [(header::CONTENT_TYPE, "application/json")],
            body,
        )
            .into_response()
    }
}

/// Decodes a ConnectRPC unary protobuf request (`application/proto` or `application/connect+proto`),
/// runs the async handler, and encodes the protobuf response in the matching wire format.
pub async fn handle_unary<Req, Resp, F, Fut>(
    headers: HeaderMap,
    body: Bytes,
    handler: F,
) -> Response
where
    Req: Message + Default,
    Resp: Message,
    F: FnOnce(Req) -> Fut,
    Fut: std::future::Future<Output = Result<Resp, ConnectError>>,
{
    let content_type = headers
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .unwrap_or(CONTENT_TYPE_PROTO);

    let is_enveloped = content_type.starts_with(CONTENT_TYPE_CONNECT_PROTO);

    let payload = if is_enveloped {
        if body.len() < 5 {
            return ConnectError::invalid_argument("truncated connect envelope").into_response();
        }
        let len = u32::from_be_bytes([body[1], body[2], body[3], body[4]]) as usize;
        if body.len() < 5 + len {
            return ConnectError::invalid_argument("incomplete connect frame").into_response();
        }
        &body[5..5 + len]
    } else {
        &body[..]
    };

    let req = match Req::decode(payload) {
        Ok(r) => r,
        Err(e) => {
            return ConnectError::invalid_argument(format!("failed to decode protobuf: {e}"))
                .into_response();
        }
    };

    let resp = match handler(req).await {
        Ok(r) => r,
        Err(e) => return e.into_response(),
    };

    let encoded = resp.encode_to_vec();
    if is_enveloped {
        let mut frame = Vec::with_capacity(5 + encoded.len());
        frame.push(0u8);
        frame.extend_from_slice(&(encoded.len() as u32).to_be_bytes());
        frame.extend_from_slice(&encoded);
        (
            StatusCode::OK,
            [(header::CONTENT_TYPE, CONTENT_TYPE_CONNECT_PROTO)],
            frame,
        )
            .into_response()
    } else {
        (
            StatusCode::OK,
            [(header::CONTENT_TYPE, CONTENT_TYPE_PROTO)],
            encoded,
        )
            .into_response()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::to_bytes;
    use monitoring_proto::monitoring::v1::{
        GetOverviewRequest, GetOverviewResponse, HealthSummary,
    };

    #[tokio::test]
    async fn roundtrip_unary_proto() {
        let req_bytes = Bytes::from(GetOverviewRequest {}.encode_to_vec());
        let mut headers = HeaderMap::new();
        headers.insert(header::CONTENT_TYPE, CONTENT_TYPE_PROTO.parse().unwrap());

        let resp = handle_unary(headers, req_bytes, |_req: GetOverviewRequest| async {
            Ok(GetOverviewResponse {
                timestamp_unix: 123456,
                health: Some(HealthSummary {
                    overall_status: "healthy".to_string(),
                    internet_ok: true,
                    ..Default::default()
                }),
                ..Default::default()
            })
        })
        .await;

        assert_eq!(resp.status(), StatusCode::OK);
        let out_bytes = to_bytes(resp.into_body(), 1024 * 1024).await.unwrap();
        let decoded = GetOverviewResponse::decode(&out_bytes[..]).unwrap();
        assert_eq!(decoded.timestamp_unix, 123456);
        assert_eq!(decoded.health.unwrap().overall_status, "healthy");
    }
}
