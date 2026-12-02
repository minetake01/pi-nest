//! The small JSON-RPC surface the Hub exposes to a UI.
//!
//! The Hub mixes ACP's camelCase methods with snake_case harness extensions.
//! Values that the GUI does not interpret are kept as `serde_json::Value` so a
//! newer Pi entry or proxy payload cannot make the whole client fail.

use serde_json::{Value, json};

pub const INITIALIZE: &str = "initialize";
pub const NODES_LIST: &str = "_hub/nodes.list";
pub const NODES_MODELS: &str = "_hub/nodes.models";
pub const NODES_SET_DEFAULTS: &str = "_hub/nodes.set_defaults";
pub const SESSIONS_LIST: &str = "_hub/sessions.list";
pub const SESSIONS_CREATE: &str = "_hub/sessions.create";
pub const SESSIONS_SUBSCRIBE: &str = "_hub/sessions.subscribe";
pub const SESSIONS_OWNERSHIP: &str = "_hub/sessions.ownership";
pub const SESSION_STEERING: &str = "_session/steering";
pub const SESSION_PROMPT: &str = "session/prompt";
pub const SESSION_CANCEL: &str = "session/cancel";
pub const SESSION_RESUME: &str = "session/resume";
pub const SESSION_SET_CONFIG_OPTION: &str = "session/set_config_option";
pub const SESSION_SET_TITLE: &str = "_session/set_title";

pub const EVENT_NOTIFICATION: &str = "_hub/event";
pub const SESSION_UPDATE: &str = "session/update";
pub const PROXY_EVENT: &str = "_proxy/event";
pub const PROXY_NEEDS_HUMAN: &str = "_proxy/needs_human";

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

pub fn notification(method: &str, params: Value) -> Value {
    json!({
        "jsonrpc": "2.0",
        "method": method,
        "params": params,
    })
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
