use std::{sync::Arc, time::Duration};

use serde_json::Value;
use telrio_proto::{
    lanes::{LaneQueue, LinkReader},
    link::{self, Link, Role},
    ClientPlatform, ClientToHub, HubEndpoint, LinkTiming, RawWireFrame,
};
use tokio::{
    net::TcpStream,
    sync::mpsc,
    time::{sleep, timeout},
};

use crate::{bridge::Internal, config::Config};

const CONNECT_TIMEOUT: Duration = Duration::from_secs(5);
const PING_EVERY: Duration = Duration::from_secs(5);
const SILENCE_LIMIT: Duration = Duration::from_secs(16);

pub async fn observe(cfg: Config, tx: mpsc::Sender<Internal>) {
    loop {
        let mut replaced = false;
        if let Some(token) = crate::config::load_token(&cfg.hub_env) {
            replaced = run_session(&cfg, &token, &tx).await;
        }
        let _ = tx.send(Internal::SessionEnded { replaced }).await;
        if replaced {
            return;
        }
        sleep(cfg.reconnect()).await;
    }
}

async fn connect(cfg: &Config, token: &str) -> Option<Link<TcpStream>> {
    let endpoint = HubEndpoint::parse(&cfg.hub_addr).ok()?;
    let stream = TcpStream::connect(&cfg.hub_addr).await.ok()?;
    let mut client = link::open(stream, &endpoint, Role::Client, token.as_bytes())
        .await
        .ok()?;
    let auth = ClientToHub::Auth {
        client_id: cfg.client_id.clone(),
        client_name: cfg.client_name.clone(),
        platform: ClientPlatform::Cli,
        manual: false,
        foreground: false,
    };
    client
        .send(RawWireFrame::encode_control(&auth).ok()?)
        .await
        .ok()?;
    Some(client)
}

async fn run_session(cfg: &Config, token: &str, tx: &mpsc::Sender<Internal>) -> bool {
    let Ok(Some(Link {
        rd,
        wr,
        sealer,
        opener,
    })) = timeout(CONNECT_TIMEOUT, connect(cfg, token)).await
    else {
        return false;
    };
    let (queue, inbox) = LaneQueue::new(LinkTiming {
        ping_every: PING_EVERY,
        silence_limit: SILENCE_LIMIT,
        ..LinkTiming::default()
    });
    let queue = Arc::new(queue);
    let writer = inbox.write_messages(&queue, wr, sealer);
    let mut frames = LinkReader::new(rd, opener);
    let reader = async {
        let mut authed = false;
        loop {
            let data = tokio::select! {
                result = frames.next(&queue) => match result {
                    Ok(Some(data)) => data,
                    _ => return false,
                },
                _ = queue.overrun() => return false,
            };
            let Ok(RawWireFrame::Control(bytes)) = RawWireFrame::decode(&data) else {
                continue;
            };
            let Ok(frame) = serde_json::from_slice::<Value>(&bytes) else {
                return false;
            };
            let kind = frame
                .get("type")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
            if kind == "session_replaced" {
                return true;
            }
            if !authed && kind != "auth_ok" {
                return false;
            }
            if tx.send(Internal::HubFrame(frame)).await.is_err() {
                return false;
            }
            if !authed && kind == "auth_ok" {
                authed = true;
                if tx.send(Internal::SessionReady(queue.clone())).await.is_err() {
                    return false;
                }
            }
        }
    };
    tokio::select! {
        _ = writer => false,
        _ = queue.liveness().expired() => false,
        result = reader => result,
    }
}
