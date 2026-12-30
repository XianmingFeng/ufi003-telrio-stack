use std::{
    collections::{HashMap, HashSet},
    sync::Arc,
    time::{SystemTime, UNIX_EPOCH},
};

use serde_json::{json, Value};
use telrio_proto::{lanes::LaneQueue, ClientToHub, LineAccessMode};
use tokio::sync::{mpsc, oneshot};

use crate::state::{events_for, Snapshot};

pub struct CommandRequest {
    pub name: String,
    pub action: String,
    pub value: Value,
}

#[derive(Debug, PartialEq)]
pub struct CommandReply {
    pub message: String,
    pub preview: Option<Value>,
}

pub enum Internal {
    HubFrame(Value),
    SessionReady(Arc<LaneQueue>),
    SessionEnded { replaced: bool },
    Subscribe {
        conn: u64,
        topics: Option<HashSet<String>>,
        out: mpsc::Sender<String>,
    },
    Unsubscribe { conn: u64 },
    StatusRequest { out: mpsc::Sender<String> },
    Command {
        request: CommandRequest,
        reply: oneshot::Sender<Result<CommandReply, String>>,
    },
}

struct Sub {
    topics: Option<HashSet<String>>,
    tx: mpsc::Sender<String>,
}

pub struct Bridge {
    target: String,
    snapshot: Snapshot,
    connected: bool,
    replaced: bool,
    session: Option<Arc<LaneQueue>>,
    pending: HashMap<u64, oneshot::Sender<Result<CommandReply, String>>>,
    subs: HashMap<u64, Sub>,
    seq: u64,
    next_req: u64,
}

impl Bridge {
    pub fn new(target: String) -> Self {
        Self {
            target,
            snapshot: Snapshot::default(),
            connected: false,
            replaced: false,
            session: None,
            pending: HashMap::new(),
            subs: HashMap::new(),
            seq: 0,
            next_req: seed_req_id(),
        }
    }

    pub async fn run(mut self, mut rx: mpsc::Receiver<Internal>) {
        while let Some(message) = rx.recv().await {
            match message {
                Internal::HubFrame(frame) => self.handle_frame(frame),
                Internal::SessionReady(queue) => self.session = Some(queue),
                Internal::SessionEnded { replaced } => self.handle_session_ended(replaced),
                Internal::Subscribe { conn, topics, out } => self.handle_subscribe(conn, topics, out),
                Internal::Unsubscribe { conn } => {
                    self.subs.remove(&conn);
                }
                Internal::StatusRequest { out } => {
                    let _ = out.try_send(self.snapshot_line());
                }
                Internal::Command { request, reply } => {
                    self.handle_command(&request, reply);
                }
            }
        }
    }

    fn snapshot_line(&self) -> String {
        let state = self.snapshot.state().cloned().unwrap_or(Value::Null);
        json!({
            "v": 1,
            "type": "snapshot",
            "connected": self.connected,
            "replaced": self.replaced,
            "state": state,
        })
        .to_string()
    }

    fn handle_subscribe(&mut self, conn: u64, topics: Option<HashSet<String>>, out: mpsc::Sender<String>) {
        if out.try_send(self.snapshot_line()).is_err() {
            return;
        }
        self.subs.insert(conn, Sub { topics, tx: out });
    }

    fn handle_frame(&mut self, frame: Value) {
        let kind = frame.get("type").and_then(Value::as_str).unwrap_or("");
        match kind {
            "auth_ok" => {
                self.snapshot.set_from_auth_ok(&frame);
                self.connected = true;
                self.replaced = false;
                let line = self.snapshot_line();
                self.broadcast_line(&line);
                eprintln!("ufi-bridge: hub session ready");
            }
            "cmd_ack" => self.handle_ack(&frame),
            _ => {
                self.snapshot.apply_state_frame(&frame);
                for event in events_for(&frame) {
                    self.broadcast_event(event.topic, event.data);
                }
            }
        }
    }

    fn handle_ack(&mut self, frame: &Value) {
        let Some(req_id) = frame.get("req_id").and_then(Value::as_u64) else {
            return;
        };
        let Some(reply) = self.pending.remove(&req_id) else {
            return;
        };
        let ok = frame.get("ok").and_then(Value::as_bool).unwrap_or(false);
        let message = frame.get("message").and_then(Value::as_str).unwrap_or("").trim();
        let result = if ok {
            Ok(CommandReply {
                message: message.to_string(),
                preview: frame.get("preview").filter(|value| !value.is_null()).cloned(),
            })
        } else {
            Err(if message.is_empty() {
                "rejected".to_string()
            } else {
                message.to_string()
            })
        };
        let _ = reply.send(result);
    }

    fn handle_session_ended(&mut self, replaced: bool) {
        let was_connected = self.connected;
        let was_replaced = self.replaced;
        self.session = None;
        self.connected = false;
        self.replaced |= replaced;
        self.fail_pending("hub_disconnected");
        if was_connected || (self.replaced && !was_replaced) {
            let line = json!({
                "v": 1,
                "type": "status",
                "connected": false,
                "replaced": self.replaced,
            })
            .to_string();
            self.broadcast_line(&line);
            eprintln!("ufi-bridge: hub session ended replaced={}", self.replaced);
        }
    }

    fn handle_command(&mut self, request: &CommandRequest, reply: oneshot::Sender<Result<CommandReply, String>>) {
        match request.name.as_str() {
            "cell" => self.handle_cell(&request.action, reply),
            "esim" => self.handle_esim(request, reply),
            _ => {
                let _ = reply.send(Err("unknown_command".into()));
            }
        }
    }

    fn handle_cell(&mut self, action: &str, reply: oneshot::Sender<Result<CommandReply, String>>) {
        let Some(queue) = self.session.clone() else {
            let _ = reply.send(Err("no_hub_session".into()));
            return;
        };
        if self.snapshot.target_busy(&self.target) {
            let _ = reply.send(Err("busy".into()));
            return;
        }
        let req_id = self.next_req;
        self.next_req = self.next_req.wrapping_add(1);
        let command = match action {
            "on" | "off" => ClientToHub::SetFlightMode {
                req_id,
                device_id: self.target.clone(),
                flight_mode: action == "off",
            },
            "volte" | "vowifi" => {
                let Some(iccid) = self.snapshot.target_card_iccid(&self.target) else {
                    let _ = reply.send(Err("no_card".into()));
                    return;
                };
                ClientToHub::SetLineMode {
                    req_id,
                    device_id: self.target.clone(),
                    iccid,
                    mode: if action == "volte" {
                        LineAccessMode::Volte
                    } else {
                        LineAccessMode::Vowifi
                    },
                }
            }
            _ => {
                let _ = reply.send(Err("invalid_action".into()));
                return;
            }
        };
        self.send_command(queue, req_id, command, reply);
    }

    fn handle_esim(&mut self, request: &CommandRequest, reply: oneshot::Sender<Result<CommandReply, String>>) {
        let Some(queue) = self.session.clone() else {
            let _ = reply.send(Err("no_hub_session".into()));
            return;
        };
        let op = match crate::esim::parse_op(&request.value) {
            Ok(op) => op,
            Err(error) => {
                let _ = reply.send(Err(error));
                return;
            }
        };
        let req_id = self.next_req;
        self.next_req = self.next_req.wrapping_add(1);
        let command = ClientToHub::Esim {
            req_id,
            device_id: self.target.clone(),
            op,
        };
        self.send_command(queue, req_id, command, reply);
    }

    fn send_command(
        &mut self,
        queue: Arc<LaneQueue>,
        req_id: u64,
        command: ClientToHub,
        reply: oneshot::Sender<Result<CommandReply, String>>,
    ) {
        if !queue.send(&command) {
            let _ = reply.send(Err("send_failed".into()));
            return;
        }
        self.pending.insert(req_id, reply);
    }

    fn fail_pending(&mut self, error: &str) {
        for (_, reply) in self.pending.drain() {
            let _ = reply.send(Err(error.to_string()));
        }
    }

    fn broadcast_line(&mut self, line: &str) {
        let mut dead = Vec::new();
        for (id, sub) in &self.subs {
            if sub.tx.try_send(line.to_string()).is_err() {
                dead.push(*id);
            }
        }
        for id in dead {
            self.subs.remove(&id);
        }
    }

    fn broadcast_event(&mut self, topic: &str, data: Value) {
        self.seq += 1;
        let line = json!({
            "v": 1,
            "type": "event",
            "topic": topic,
            "seq": self.seq,
            "data": data,
        })
        .to_string();
        let mut dead = Vec::new();
        for (id, sub) in &self.subs {
            if sub.topics.as_ref().is_some_and(|topics| !topics.contains(topic)) {
                continue;
            }
            if sub.tx.try_send(line.clone()).is_err() {
                dead.push(*id);
            }
        }
        for id in dead {
            self.subs.remove(&id);
        }
    }
}

fn seed_req_id() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_micros() as u64
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;
    use telrio_proto::{
        lanes::Outbound,
        LinkTiming, RawWireFrame,
    };

    fn parse_line(line: &str) -> Value {
        serde_json::from_str(line).unwrap()
    }

    fn command(name: &str, action: &str, extra: Value) -> CommandRequest {
        let mut value = extra;
        value["name"] = json!(name);
        value["action"] = json!(action);
        CommandRequest {
            name: name.into(),
            action: action.into(),
            value,
        }
    }

    async fn next_control(inbox: &mut telrio_proto::lanes::LaneInbox, queue: &Arc<LaneQueue>) -> Value {
        let frame = match tokio::time::timeout(Duration::from_secs(1), inbox.next(queue))
            .await
            .unwrap()
            .unwrap()
        {
            Outbound::Frame(frame) => frame,
            _ => panic!("control frame expected"),
        };
        let RawWireFrame::Control(bytes) = RawWireFrame::decode(&frame).unwrap() else {
            panic!("control wire frame expected");
        };
        serde_json::from_slice(&bytes).unwrap()
    }

    #[tokio::test]
    async fn subscribers_get_snapshot_and_filtered_events() {
        let (tx, rx) = mpsc::channel(32);
        let task = tokio::spawn(Bridge::new("node-a".into()).run(rx));
        let (out_tx, mut out_rx) = mpsc::channel(32);
        tx.send(Internal::Subscribe {
            conn: 1,
            topics: Some(HashSet::from(["state".to_string()])),
            out: out_tx,
        })
        .await
        .unwrap();

        let first = parse_line(&out_rx.recv().await.unwrap());
        assert_eq!(first["type"], "snapshot");
        assert_eq!(first["connected"], false);

        tx.send(Internal::HubFrame(json!({
            "type": "auth_ok",
            "store_epoch": "e",
            "hub": {},
            "devices": [{"device_id": "node-a"}],
        })))
        .await
        .unwrap();
        let second = parse_line(&out_rx.recv().await.unwrap());
        assert_eq!(second["type"], "snapshot");
        assert_eq!(second["connected"], true);

        tx.send(Internal::HubFrame(json!({
            "type": "device_updated",
            "device": {"device_id": "node-a"},
        })))
        .await
        .unwrap();
        let third = parse_line(&out_rx.recv().await.unwrap());
        assert_eq!(third["type"], "event");
        assert_eq!(third["topic"], "state");

        tx.send(Internal::HubFrame(json!({
            "type": "sms_appended",
            "records": [{"device_id": "node-a", "direction": "in", "timestamp_sec": 1}],
        })))
        .await
        .unwrap();
        assert!(tokio::time::timeout(Duration::from_millis(50), out_rx.recv())
            .await
            .is_err());

        tx.send(Internal::SessionEnded { replaced: false }).await.unwrap();
        let status = parse_line(&out_rx.recv().await.unwrap());
        assert_eq!(status["type"], "status");
        assert_eq!(status["connected"], false);
        task.abort();
    }

    #[tokio::test]
    async fn cell_command_maps_to_hub_frame_and_resolves_ack() {
        let (tx, rx) = mpsc::channel(32);
        let task = tokio::spawn(Bridge::new("node-a".into()).run(rx));
        let (queue, mut inbox) = LaneQueue::new(LinkTiming::default());
        let queue = Arc::new(queue);
        tx.send(Internal::HubFrame(json!({
            "type": "auth_ok",
            "devices": [{
                "device_id": "node-a",
                "card_slot": {"state": "physical", "iccid": "8986001"},
                "active_calls": [],
            }],
        })))
        .await
        .unwrap();
        tx.send(Internal::SessionReady(queue.clone())).await.unwrap();

        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: CommandRequest {
                name: "cell".into(),
                action: "volte".into(),
                value: json!({"name": "cell", "action": "volte"}),
            },
            reply: reply_tx,
        })
        .await
        .unwrap();
        let frame = match tokio::time::timeout(Duration::from_secs(1), inbox.next(&queue))
            .await
            .unwrap()
            .unwrap()
        {
            Outbound::Frame(frame) => frame,
            _ => panic!("control frame expected"),
        };
        let RawWireFrame::Control(bytes) = RawWireFrame::decode(&frame).unwrap() else {
            panic!("control wire frame expected");
        };
        let sent: Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(sent["type"], "set_line_mode");
        assert_eq!(sent["device_id"], "node-a");
        assert_eq!(sent["iccid"], "8986001");
        assert_eq!(sent["mode"], "volte");
        let req_id = sent["req_id"].as_u64().unwrap();

        tx.send(Internal::HubFrame(json!({
            "type": "cmd_ack",
            "req_id": req_id,
            "ok": true,
            "message": "ok",
        })))
        .await
        .unwrap();
        assert!(reply_rx.await.unwrap().is_ok());
        task.abort();
    }

    #[tokio::test]
    async fn cell_command_without_session_or_while_busy_fails() {
        let (tx, rx) = mpsc::channel(32);
        let task = tokio::spawn(Bridge::new("node-a".into()).run(rx));
        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: CommandRequest {
                name: "cell".into(),
                action: "on".into(),
                value: json!({"name": "cell", "action": "on"}),
            },
            reply: reply_tx,
        })
        .await
        .unwrap();
        assert_eq!(reply_rx.await.unwrap(), Err("no_hub_session".into()));

        tx.send(Internal::HubFrame(json!({
            "type": "auth_ok",
            "devices": [{
                "device_id": "node-a",
                "card_slot": {"state": "physical", "iccid": "8986001"},
                "active_calls": [{"phase": "ringing"}],
            }],
        })))
        .await
        .unwrap();
        let (queue, _inbox) = LaneQueue::new(LinkTiming::default());
        tx.send(Internal::SessionReady(Arc::new(queue))).await.unwrap();
        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: CommandRequest {
                name: "cell".into(),
                action: "off".into(),
                value: json!({"name": "cell", "action": "off"}),
            },
            reply: reply_tx,
        })
        .await
        .unwrap();
        assert_eq!(reply_rx.await.unwrap(), Err("busy".into()));
        task.abort();
    }

    #[tokio::test]
    async fn esim_preview_maps_to_hub_frame_and_returns_preview() {
        let (tx, rx) = mpsc::channel(32);
        let task = tokio::spawn(Bridge::new("node-a".into()).run(rx));
        let (queue, mut inbox) = LaneQueue::new(LinkTiming::default());
        let queue = Arc::new(queue);
        tx.send(Internal::HubFrame(json!({
            "type": "auth_ok",
            "devices": [{
                "device_id": "node-a",
                "card_slot": {
                    "state": "euicc",
                    "eid": "89049032000000000000000000000001",
                    "active_iccid": "",
                    "profiles": [],
                },
                "active_calls": [],
            }],
        })))
        .await
        .unwrap();
        tx.send(Internal::SessionReady(queue.clone())).await.unwrap();

        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: command(
                "esim",
                "preview",
                json!({"activation_code": "LPA:1$smdp.example.com$MATCH-1"}),
            ),
            reply: reply_tx,
        })
        .await
        .unwrap();
        let sent = next_control(&mut inbox, &queue).await;
        assert_eq!(sent["type"], "esim");
        assert_eq!(sent["device_id"], "node-a");
        assert_eq!(sent["op"]["op"], "preview");
        assert_eq!(sent["op"]["activation_code"], "LPA:1$smdp.example.com$MATCH-1");
        let req_id = sent["req_id"].as_u64().unwrap();

        let preview = json!({
            "provider": "Carrier",
            "profile_name": "Travel",
            "iccid": "8986000000000000001",
            "confirmation_code_required": false,
        });
        tx.send(Internal::HubFrame(json!({
            "type": "cmd_ack",
            "req_id": req_id,
            "ok": true,
            "message": "preview_ready",
            "preview": preview,
        })))
        .await
        .unwrap();
        assert_eq!(
            reply_rx.await.unwrap(),
            Ok(CommandReply {
                message: "preview_ready".into(),
                preview: Some(preview),
            })
        );
        task.abort();
    }

    #[tokio::test]
    async fn esim_requires_session_and_reports_ack_errors() {
        let (tx, rx) = mpsc::channel(32);
        let task = tokio::spawn(Bridge::new("node-a".into()).run(rx));
        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: command(
                "esim",
                "install",
                json!({
                    "activation_code": "LPA:1$smdp.example.com$MATCH-1",
                    "expected_eid": "89049032000000000000000000000001",
                    "expected_iccid": "8986000000000000001",
                    "confirmation_code": "1234",
                }),
            ),
            reply: reply_tx,
        })
        .await
        .unwrap();
        assert_eq!(reply_rx.await.unwrap(), Err("no_hub_session".into()));

        let (queue, mut inbox) = LaneQueue::new(LinkTiming::default());
        let queue = Arc::new(queue);
        tx.send(Internal::HubFrame(json!({
            "type": "auth_ok",
            "devices": [{"device_id": "node-a", "card_slot": {"state": "euicc", "eid": "e", "active_iccid": "", "profiles": []}, "active_calls": []}],
        })))
        .await
        .unwrap();
        tx.send(Internal::SessionReady(queue.clone())).await.unwrap();

        // Install forwards the full operation; hub-side errors come back as error strings.
        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: command(
                "esim",
                "install",
                json!({
                    "activation_code": "LPA:1$smdp.example.com$MATCH-1",
                    "expected_eid": "89049032000000000000000000000001",
                    "expected_iccid": "8986000000000000001",
                    "confirmation_code": " 1234 ",
                }),
            ),
            reply: reply_tx,
        })
        .await
        .unwrap();
        let sent = next_control(&mut inbox, &queue).await;
        assert_eq!(sent["type"], "esim");
        assert_eq!(sent["op"]["op"], "install");
        assert_eq!(sent["op"]["expected_eid"], "89049032000000000000000000000001");
        assert_eq!(sent["op"]["expected_iccid"], "8986000000000000001");
        assert_eq!(sent["op"]["confirmation_code"], "1234");
        let req_id = sent["req_id"].as_u64().unwrap();
        tx.send(Internal::HubFrame(json!({
            "type": "cmd_ack",
            "req_id": req_id,
            "ok": false,
            "message": "not_euicc",
        })))
        .await
        .unwrap();
        assert_eq!(reply_rx.await.unwrap(), Err("not_euicc".into()));

        // Validation failures are rejected locally without sending anything to the hub.
        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: command("esim", "preview", json!({"activation_code": "bad"})),
            reply: reply_tx,
        })
        .await
        .unwrap();
        assert_eq!(reply_rx.await.unwrap(), Err("invalid_activation_code".into()));

        let (reply_tx, reply_rx) = oneshot::channel();
        tx.send(Internal::Command {
            request: command("other", "x", json!({})),
            reply: reply_tx,
        })
        .await
        .unwrap();
        assert_eq!(reply_rx.await.unwrap(), Err("unknown_command".into()));
        task.abort();
    }
}
