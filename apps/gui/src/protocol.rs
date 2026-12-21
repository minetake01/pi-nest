//! PiNest internal JSON-RPC 2.0 protocol surface between GUI and Hub.
//!
//! All methods use one consistent `snake_case` namespace matching
//! `packages/shared/src/protocol.ts`.

use serde_json::{Value, json};

pub const HUB_HELLO: &str = "hub.hello";
pub const NODES_LIST: &str = "nodes.list";
pub const NODES_MODELS: &str = "nodes.models";
pub const NODES_SET_DEFAULTS: &str = "nodes.set_defaults";
pub const NODES_SIDECAR_STATUS: &str = "nodes.sidecar_status";
pub const NODES_SIDECAR_INSTALL: &str = "nodes.sidecar_install";
pub const NODES_SIDECAR_UPDATE: &str = "nodes.sidecar_update";
pub const NODES_SIDECAR_OAUTH_START: &str = "nodes.sidecar_oauth_start";
pub const NODES_SIDECAR_OAUTH_STATUS: &str = "nodes.sidecar_oauth_status";
pub const NODES_SIDECAR_OAUTH_CALLBACK: &str = "nodes.sidecar_oauth_callback";
pub const NODES_SIDECAR_OAUTH_CANCEL: &str = "nodes.sidecar_oauth_cancel";
pub const SESSIONS_LIST: &str = "sessions.list";
pub const SESSIONS_CREATE: &str = "sessions.create";
pub const SESSIONS_SUBSCRIBE: &str = "sessions.subscribe";
pub const SESSIONS_PROMPT: &str = "sessions.prompt";
pub const SESSIONS_STEER: &str = "sessions.steer";
pub const SESSIONS_CANCEL: &str = "sessions.cancel";
pub const SESSIONS_SET_CONFIG: &str = "sessions.set_config";
pub const SESSIONS_SET_TITLE: &str = "sessions.set_title";
pub const PERMISSIONS_RESPOND: &str = "permissions.respond";

pub const HUB_EVENT: &str = "hub.event";
pub const HUB_NODES_CHANGED: &str = "hub.nodes_changed";
pub const SESSION_STREAM: &str = "session.stream";
pub const SESSION_PERMISSION_REQUESTED: &str = "session.permission_requested";

#[derive(Clone, Debug)]
pub struct RpcError {
    pub code: i64,
    pub message: String,
}

impl RpcError {
    pub fn from_value(value: &Value) -> RpcError {
        RpcError {
            code: value.get("code").and_then(Value::as_i64).unwrap_or(-32603),
            message: value
                .get("message")
                .and_then(Value::as_str)
                .unwrap_or("Hub request failed")
                .to_owned(),
        }
    }

    pub fn is_auth(&self) -> bool {
        self.code == -32003
    }
}

#[derive(Clone, Debug)]
pub enum Incoming {
    Response {
        id: u64,
        result: Result<Value, RpcError>,
    },
    Request {
        id: Value,
        method: String,
    },
    Notification {
        method: String,
        params: Value,
    },
    Invalid(String),
}

pub fn request(id: u64, method: &str, params: Option<Value>) -> Value {
    let mut value = json!({
        "jsonrpc": "2.0",
        "id": id,
        "method": method,
    });
    if let Some(params) = params {
        value["params"] = params;
    }
    value
}

pub fn error_response(id: Value, code: i64, message: &str) -> Value {
    json!({
        "jsonrpc": "2.0",
        "id": id,
        "error": { "code": code, "message": message },
    })
}

pub fn parse_incoming(value: &Value) -> Incoming {
    let Some(object) = value.as_object() else {
        return Incoming::Invalid("JSON-RPC message is not an object".to_owned());
    };

    if let Some(method) = object.get("method").and_then(Value::as_str) {
        let params = object.get("params").cloned().unwrap_or_else(|| json!({}));
        return match object.get("id") {
            Some(id) => Incoming::Request {
                id: id.clone(),
                method: method.to_owned(),
            },
            None => Incoming::Notification {
                method: method.to_owned(),
                params,
            },
        };
    }

    let Some(id) = object.get("id") else {
        return Incoming::Invalid("JSON-RPC message has no id and no method".to_owned());
    };
    let Some(id) = id.as_u64() else {
        return Incoming::Invalid("JSON-RPC response id is not an unsigned integer".to_owned());
    };
    if let Some(error) = object.get("error") {
        return Incoming::Response {
            id,
            result: Err(RpcError::from_value(error)),
        };
    }
    match object.get("result") {
        Some(result) => Incoming::Response {
            id,
            result: Ok(result.clone()),
        },
        None => Incoming::Invalid("JSON-RPC response has neither result nor error".to_owned()),
    }
}
