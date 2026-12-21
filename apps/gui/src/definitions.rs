//! Hub-managed skill and MCP definitions shown on the settings page.

use serde_json::Value;

#[derive(Clone, Debug, Default)]
pub struct DefinitionsUi {
    pub loading: bool,
    pub loaded: bool,
    pub error: Option<String>,
    pub notice: Option<String>,
    pub skills: Vec<SkillRow>,
    pub mcp_servers: Vec<McpRow>,
}

#[derive(Clone, Debug)]
pub struct SkillRow {
    pub id: String,
    pub name: String,
    pub description: String,
    pub source: String,
    pub version: u64,
    pub files: usize,
}

#[derive(Clone, Debug)]
pub struct McpRow {
    pub id: String,
    pub name: String,
    pub command: Vec<String>,
    pub url: String,
    pub version: u64,
    pub files: usize,
}

fn text(object: &serde_json::Map<String, Value>, key: &str) -> String {
    object
        .get(key)
        .and_then(Value::as_str)
        .unwrap_or_default()
        .to_owned()
}

pub fn parse_manifest(bytes: &[u8]) -> Result<(Vec<SkillRow>, Vec<McpRow>), String> {
    let value: Value =
        serde_json::from_slice(bytes).map_err(|error| format!("definitions: {error}"))?;
    let array = |key: &str| {
        value
            .get(key)
            .and_then(Value::as_array)
            .cloned()
            .unwrap_or_default()
    };
    let mut skills = Vec::new();
    for item in array("skills") {
        let Some(object) = item.as_object() else {
            continue;
        };
        skills.push(SkillRow {
            id: text(object, "id"),
            name: text(object, "name"),
            description: text(object, "description"),
            source: text(object, "source"),
            version: object.get("version").and_then(Value::as_u64).unwrap_or(0),
            files: object
                .get("files")
                .and_then(Value::as_array)
                .map(|files| files.len())
                .unwrap_or(0),
        });
    }
    let mut mcp_servers = Vec::new();
    for item in array("mcp_servers") {
        let Some(object) = item.as_object() else {
            continue;
        };
        mcp_servers.push(McpRow {
            id: text(object, "id"),
            name: text(object, "name"),
            command: object
                .get("command")
                .and_then(Value::as_array)
                .map(|items| {
                    items
                        .iter()
                        .filter_map(Value::as_str)
                        .map(str::to_owned)
                        .collect()
                })
                .unwrap_or_default(),
            url: text(object, "url"),
            version: object.get("version").and_then(Value::as_u64).unwrap_or(0),
            files: object
                .get("files")
                .and_then(Value::as_array)
                .map(|files| files.len())
                .unwrap_or(0),
        });
    }
    Ok((skills, mcp_servers))
}
