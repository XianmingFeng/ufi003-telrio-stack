use std::time::Duration;

pub const DEFAULT_HUB_ADDR: &str = "127.0.0.1:9472";
pub const DEFAULT_HUB_ENV: &str = "/etc/telrio/hub.env";
pub const DEFAULT_SOCKET: &str = "/run/ufi-bridge/hub.sock";
pub const DEFAULT_TARGET: &str = "example-node";
pub const DEFAULT_CLIENT_NAME: &str = "UFI003 Bridge";
pub const DEFAULT_RECONNECT_SECS: u64 = 3;

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Config {
    pub hub_addr: String,
    pub hub_env: String,
    pub socket: String,
    pub target: String,
    pub client_id: String,
    pub client_name: String,
    pub reconnect_secs: u64,
}

impl Config {
    pub fn from_env() -> Self {
        Self::resolve(|key| std::env::var(key).ok(), hostname())
    }

    pub fn resolve<F>(lookup: F, default_target: String) -> Self
    where
        F: Fn(&str) -> Option<String>,
    {
        let get = |key: &str| {
            lookup(key)
                .map(|value| value.trim().to_string())
                .filter(|value| !value.is_empty())
        };
        let target = get("UFI_NODE_ID").unwrap_or(default_target);
        let client_id = get("UFI_BRIDGE_CLIENT_ID")
            .unwrap_or_else(|| default_client_id(&target));
        let client_name = get("UFI_BRIDGE_CLIENT_NAME").unwrap_or_else(|| DEFAULT_CLIENT_NAME.to_string());
        let reconnect_secs = get("UFI_BRIDGE_RECONNECT_SECS")
            .and_then(|value| value.parse::<u64>().ok())
            .filter(|value| *value > 0)
            .unwrap_or(DEFAULT_RECONNECT_SECS);
        Self {
            hub_addr: get("UFI_HUB_ADDR").unwrap_or_else(|| DEFAULT_HUB_ADDR.to_string()),
            hub_env: get("UFI_HUB_ENV").unwrap_or_else(|| DEFAULT_HUB_ENV.to_string()),
            socket: get("UFI_BRIDGE_SOCKET").unwrap_or_else(|| DEFAULT_SOCKET.to_string()),
            target,
            client_id,
            client_name,
            reconnect_secs,
        }
    }

    pub fn reconnect(&self) -> Duration {
        Duration::from_secs(self.reconnect_secs)
    }
}

/// Keep the existing local CLI slot identity by default so a bridge replaces
/// the previously installed local client without changing Hub ownership.
fn default_client_id(target: &str) -> String {
    format!("{target}-local-led-v1")
}

pub fn hostname() -> String {
    std::fs::read_to_string("/proc/sys/kernel/hostname")
        .ok()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty())
        .unwrap_or_else(|| DEFAULT_TARGET.to_string())
}

pub fn load_token(path: &str) -> Option<String> {
    let text = std::fs::read_to_string(path).ok()?;
    text.lines()
        .find_map(|line| line.strip_prefix("TELRIO_CLIENT_TOKEN="))
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(str::to_string)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn lookup(key: &'static str, value: &'static str) -> impl Fn(&str) -> Option<String> {
        move |asked: &str| (asked == key).then(|| value.to_string())
    }

    #[test]
    fn defaults_derive_target_and_client_id() {
        let cfg = Config::resolve(|_| None, "node-a".into());
        assert_eq!(cfg.hub_addr, DEFAULT_HUB_ADDR);
        assert_eq!(cfg.socket, DEFAULT_SOCKET);
        assert_eq!(cfg.target, "node-a");
        assert_eq!(cfg.client_id, "node-a-local-led-v1");
        assert_eq!(cfg.client_name, DEFAULT_CLIENT_NAME);
        assert_eq!(cfg.reconnect_secs, DEFAULT_RECONNECT_SECS);
    }

    #[test]
    fn environment_overrides_and_trims_values() {
        let get = |key: &str| match key {
            "UFI_NODE_ID" => Some("  node-b ".to_string()),
            "UFI_BRIDGE_SOCKET" => Some("/tmp/test.sock".to_string()),
            "UFI_BRIDGE_RECONNECT_SECS" => Some("7".to_string()),
            _ => None,
        };
        let cfg = Config::resolve(get, "fallback".into());
        assert_eq!(cfg.target, "node-b");
        assert_eq!(cfg.client_id, "node-b-local-led-v1");
        assert_eq!(cfg.socket, "/tmp/test.sock");
        assert_eq!(cfg.reconnect_secs, 7);
    }

    #[test]
    fn invalid_reconnect_falls_back() {
        let cfg = Config::resolve(lookup("UFI_BRIDGE_RECONNECT_SECS", "0"), "n".into());
        assert_eq!(cfg.reconnect_secs, DEFAULT_RECONNECT_SECS);
        let cfg = Config::resolve(lookup("UFI_BRIDGE_RECONNECT_SECS", "bad"), "n".into());
        assert_eq!(cfg.reconnect_secs, DEFAULT_RECONNECT_SECS);
    }
}
