mod bridge;
mod config;
mod esim;
mod server;
mod session;
mod state;

use std::io;

use serde_json::json;
use tokio::sync::mpsc;

use crate::{
    bridge::{Bridge, Internal},
    config::Config,
};

#[tokio::main(flavor = "current_thread")]
async fn main() -> io::Result<()> {
    match std::env::args().nth(1).as_deref() {
        Some("--test") => {
            checks();
            println!("bridge checks passed");
            Ok(())
        }
        Some("--version") => {
            println!("ufi-bridge {}", env!("CARGO_PKG_VERSION"));
            Ok(())
        }
        None => run().await,
        _ => Err(io::ErrorKind::InvalidInput.into()),
    }
}

async fn run() -> io::Result<()> {
    let cfg = Config::load();
    let (tx, rx) = mpsc::channel::<Internal>(256);
    let actor = tokio::spawn(Bridge::new(cfg.target.clone()).run(rx));
    let observer = tokio::spawn(session::observe(cfg.clone(), tx.clone()));
    let result = server::serve(cfg.socket.clone(), tx).await;
    actor.abort();
    observer.abort();
    result
}

fn checks() {
    check_config();
    check_events();
    check_snapshot();
    check_esim();
}

fn check_config() {
    let cfg = Config::resolve(
        |key| (key == "UFI_NODE_ID").then(|| "node-a".to_string()),
        "fallback".into(),
    );
    assert_eq!(cfg.target, "node-a");
    assert_eq!(cfg.client_id, "node-a-local-led-v1");
    assert_eq!(cfg.socket, config::DEFAULT_SOCKET);
    assert_eq!(cfg.hub_addr, config::DEFAULT_HUB_ADDR);
}

fn check_events() {
    let frame = json!({
        "type": "sms_appended",
        "records": [{
            "device_id": "node-a",
            "direction": "in",
            "peer_number": "+10000000001",
            "text": "secret body",
            "timestamp_sec": 5,
            "remote_id": "5_1"
        }],
    });
    let events = state::events_for(&frame);
    assert_eq!(events.len(), 2);
    assert!(events.iter().any(|event| event.topic == "sms"));
    let notice = events
        .iter()
        .find(|event| event.topic == "sms_notice")
        .expect("sms_notice event");
    let rendered = notice.data.to_string();
    assert!(rendered.contains("\"timestamp_sec\":5"));
    assert!(!rendered.contains("secret body"));
    assert!(!rendered.contains("+10000000001"));

    let call = json!({
        "type": "incoming_call_ringing",
        "device_id": "node-a",
        "call": {"direction": "inbound", "phase": "ringing", "peer_number": "+10000000001"},
    });
    let notice = state::events_for(&call)
        .into_iter()
        .find(|event| event.topic == "call_notice")
        .expect("call_notice event");
    assert!(!notice.data.to_string().contains("+10000000001"));
}

fn check_snapshot() {
    let mut snapshot = state::Snapshot::default();
    snapshot.set_from_auth_ok(&json!({
        "type": "auth_ok",
        "store_epoch": "epoch",
        "hub": {"version": "0.1.3"},
        "devices": [{
            "device_id": "node-a",
            "card_slot": {"state": "physical", "iccid": "8986001"},
            "active_calls": [{"phase": "active"}],
        }],
    }));
    assert_eq!(snapshot.target_card_iccid("node-a").as_deref(), Some("8986001"));
    assert!(snapshot.target_busy("node-a"));
}

fn check_esim() {
    let preview = json!({
        "action": "preview",
        "activation_code": "LPA:1$smdp.example.com$MATCH-1",
    });
    assert!(matches!(
        esim::parse_op(&preview),
        Ok(telrio_proto::EsimOp::Preview { .. })
    ));
    assert_eq!(
        esim::parse_op(&json!({"action": "preview", "activation_code": "bad"})),
        Err("invalid_activation_code".to_string())
    );
    assert_eq!(
        esim::parse_op(&json!({"action": "switch", "iccid": ""})),
        Err("invalid_iccid".to_string())
    );
    assert_eq!(
        esim::parse_op(&json!({"action": "rename", "iccid": "8986001", "nickname": "卡".repeat(22)})),
        Err("esim_nickname_too_long".to_string())
    );
}
