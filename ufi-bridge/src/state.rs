use serde_json::{json, Value};

#[derive(Debug, Default)]
pub struct Snapshot {
    state: Option<Value>,
}

pub struct EventOut {
    pub topic: &'static str,
    pub data: Value,
}

impl Snapshot {
    pub fn state(&self) -> Option<&Value> {
        self.state.as_ref()
    }

    pub fn set_from_auth_ok(&mut self, frame: &Value) {
        let state = json!({
            "store_epoch": field_or_null(frame, "store_epoch"),
            "demo_mode": frame.get("demo_mode").cloned().unwrap_or(json!(false)),
            "apns_enabled": frame.get("apns_enabled").cloned().unwrap_or(json!(false)),
            "hub": field_or_null(frame, "hub"),
            "devices": frame.get("devices").cloned().unwrap_or_else(|| json!([])),
        });
        self.state = Some(state);
    }

    pub fn apply_state_frame(&mut self, frame: &Value) {
        let kind = kind_of(frame);
        let Some(state) = self.state.as_mut() else {
            return;
        };
        match kind {
            "device_updated" => {
                if let Some(device) = frame.get("device") {
                    upsert_device(state, device);
                }
            }
            "hub_updated" => {
                if let Some(hub) = frame.get("hub") {
                    state["hub"] = hub.clone();
                }
            }
            "reads_updated" => {}
            _ => {}
        }
    }

    pub fn target_card_iccid(&self, target: &str) -> Option<String> {
        let device = self.target_device(target)?;
        let slot = device.get("card_slot");
        let candidates = [
            slot.and_then(|value| value.get("iccid")),
            slot.and_then(|value| value.get("active_iccid")),
            device.get("home_iccid"),
        ];
        candidates
            .into_iter()
            .flatten()
            .filter_map(Value::as_str)
            .map(str::trim)
            .find(|value| !value.is_empty())
            .map(str::to_string)
    }

    pub fn target_busy(&self, target: &str) -> bool {
        self.target_device(target)
            .and_then(|device| device.get("active_calls"))
            .and_then(Value::as_array)
            .is_some_and(|calls| {
                calls.iter().any(|call| {
                    call.get("phase").and_then(Value::as_str) != Some("ended")
                })
            })
    }

    fn target_device(&self, target: &str) -> Option<&Value> {
        self.state
            .as_ref()?
            .get("devices")?
            .as_array()?
            .iter()
            .find(|device| device.get("device_id").and_then(Value::as_str) == Some(target))
    }
}

fn field_or_null(frame: &Value, key: &str) -> Value {
    frame.get(key).cloned().unwrap_or(Value::Null)
}

fn kind_of(frame: &Value) -> &str {
    frame.get("type").and_then(Value::as_str).unwrap_or("")
}

fn upsert_device(state: &mut Value, device: &Value) {
    let Some(id) = device.get("device_id").and_then(Value::as_str) else {
        return;
    };
    if !state["devices"].is_array() {
        state["devices"] = json!([]);
    }
    if let Some(devices) = state["devices"].as_array_mut() {
        if let Some(existing) = devices
            .iter_mut()
            .find(|item| item.get("device_id").and_then(Value::as_str) == Some(id))
        {
            *existing = device.clone();
        } else {
            devices.push(device.clone());
        }
    }
}

pub fn events_for(frame: &Value) -> Vec<EventOut> {
    match kind_of(frame) {
        "device_updated" | "hub_updated" => vec![EventOut {
            topic: "state",
            data: frame.clone(),
        }],
        "sms_appended" => {
            let mut events = vec![EventOut {
                topic: "sms",
                data: frame.clone(),
            }];
            if let Some(notice) = sms_notice(frame) {
                events.push(EventOut {
                    topic: "sms_notice",
                    data: notice,
                });
            }
            events
        }
        "sms_deleted" | "reads_updated" => vec![EventOut {
            topic: "sms",
            data: frame.clone(),
        }],
        "incoming_call_ringing" => {
            let mut events = vec![EventOut {
                topic: "calls",
                data: frame.clone(),
            }];
            if let Some(notice) = call_notice(frame) {
                events.push(EventOut {
                    topic: "call_notice",
                    data: notice,
                });
            }
            events
        }
        "call_history_appended" | "calls_deleted" => vec![EventOut {
            topic: "calls",
            data: frame.clone(),
        }],
        _ => Vec::new(),
    }
}

fn sms_notice(frame: &Value) -> Option<Value> {
    let records = frame.get("records")?.as_array()?;
    let stripped: Vec<Value> = records
        .iter()
        .filter_map(|record| {
            Some(json!({
                "device_id": record.get("device_id")?,
                "direction": record.get("direction")?,
                "timestamp_sec": record.get("timestamp_sec")?,
            }))
        })
        .collect();
    Some(json!({ "type": "sms_appended", "records": stripped }))
}

fn call_notice(frame: &Value) -> Option<Value> {
    let device_id = frame.get("device_id")?;
    let call = frame.get("call")?.as_object()?;
    Some(json!({
        "type": "incoming_call_ringing",
        "device_id": device_id,
        "call": {
            "direction": call.get("direction")?,
            "phase": call.get("phase")?,
        },
    }))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn auth_ok() -> Value {
        json!({
            "type": "auth_ok",
            "store_epoch": "epoch-1",
            "demo_mode": false,
            "apns_enabled": true,
            "hub": {"version": "0.1.3"},
            "devices": [{
                "device_id": "node-a",
                "card_slot": {"state": "physical", "iccid": "8986001"},
                "active_calls": [{"phase": "active"}],
            }],
            "reads": [{"thread": {"peer_number": "+100"}, "seq": 1}],
        })
    }

    #[test]
    fn auth_snapshot_omits_reads_and_keeps_devices() {
        let mut snapshot = Snapshot::default();
        snapshot.set_from_auth_ok(&auth_ok());
        let state = snapshot.state().unwrap();
        assert!(state.get("reads").is_none());
        assert_eq!(state["store_epoch"], "epoch-1");
        assert_eq!(snapshot.target_card_iccid("node-a").as_deref(), Some("8986001"));
        assert!(snapshot.target_busy("node-a"));
    }

    #[test]
    fn device_updates_replace_or_append() {
        let mut snapshot = Snapshot::default();
        snapshot.set_from_auth_ok(&auth_ok());
        snapshot.apply_state_frame(&json!({
            "type": "device_updated",
            "device": {"device_id": "node-a", "card_slot": {"state": "euicc", "active_iccid": "8986002"}, "active_calls": []}
        }));
        assert_eq!(snapshot.target_card_iccid("node-a").as_deref(), Some("8986002"));
        assert!(!snapshot.target_busy("node-a"));
        snapshot.apply_state_frame(&json!({
            "type": "device_updated",
            "device": {"device_id": "node-b", "home_iccid": "8986003"}
        }));
        assert_eq!(snapshot.target_card_iccid("node-b").as_deref(), Some("8986003"));
        assert_eq!(snapshot.state().unwrap()["devices"].as_array().unwrap().len(), 2);
    }

    #[test]
    fn sms_events_include_stripped_notice() {
        let events = events_for(&json!({
            "type": "sms_appended",
            "records": [{
                "seq": 9,
                "device_id": "node-a",
                "direction": "in",
                "peer_number": "+10000000001",
                "text": "secret body",
                "timestamp_sec": 1700000000,
                "remote_id": "1700000000_1"
            }],
        }));
        assert_eq!(events.len(), 2);
        let sms = events.iter().find(|event| event.topic == "sms").unwrap();
        assert_eq!(sms.data["records"][0]["text"], "secret body");
        let notice = events.iter().find(|event| event.topic == "sms_notice").unwrap();
        let rendered = notice.data.to_string();
        assert!(rendered.contains("1700000000"));
        assert!(!rendered.contains("secret body"));
        assert!(!rendered.contains("+10000000001"));
        assert!(notice.data["records"][0].get("text").is_none());
    }

    #[test]
    fn call_notice_omits_peer_number() {
        let events = events_for(&json!({
            "type": "incoming_call_ringing",
            "device_id": "node-a",
            "call": {"direction": "inbound", "phase": "ringing", "peer_number": "+10000000001", "call_id": "c1"},
        }));
        let notice = events.iter().find(|event| event.topic == "call_notice").unwrap();
        let rendered = notice.data.to_string();
        assert!(rendered.contains("ringing"));
        assert!(!rendered.contains("+10000000001"));
        assert!(!rendered.contains("c1"));
        let calls = events.iter().find(|event| event.topic == "calls").unwrap();
        assert_eq!(calls.data["call"]["peer_number"], "+10000000001");
    }

    #[test]
    fn unrelated_frames_emit_nothing() {
        assert!(events_for(&json!({"type": "cmd_ack", "req_id": 1, "ok": true})).is_empty());
        assert!(events_for(&json!({"type": "hub_updated", "hub": {}}))
            .iter()
            .any(|event| event.topic == "state"));
    }
}
