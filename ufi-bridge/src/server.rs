use std::{
    collections::HashSet,
    fs,
    os::unix::fs::PermissionsExt,
    path::Path,
    sync::atomic::{AtomicU64, Ordering},
    time::Duration,
};

use serde_json::{json, Value};
use tokio::{
    io::{AsyncBufReadExt, AsyncWriteExt, BufReader, BufWriter},
    net::{
        unix::{OwnedReadHalf, OwnedWriteHalf},
        UnixListener, UnixStream,
    },
    sync::{mpsc, oneshot},
};

use crate::bridge::{CommandReply, CommandRequest, Internal};

const MAX_LOCAL_LINE: usize = 1 << 20;
const SUB_QUEUE: usize = 256;
const COMMAND_TIMEOUT: Duration = Duration::from_secs(130);
const ESIM_COMMAND_TIMEOUT: Duration = Duration::from_secs(320);

pub async fn serve(path: String, actor: mpsc::Sender<Internal>) -> std::io::Result<()> {
    if let Some(parent) = Path::new(&path).parent() {
        fs::create_dir_all(parent)?;
    }
    match fs::remove_file(&path) {
        Ok(()) => {}
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
        Err(error) => return Err(error),
    }
    let listener = UnixListener::bind(&path)?;
    fs::set_permissions(&path, fs::Permissions::from_mode(0o600))?;
    eprintln!("ufi-bridge: listening on {path}");

    let mut sigterm = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())?;
    let mut sigint = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::interrupt())?;
    let ids = AtomicU64::new(1);
    loop {
        tokio::select! {
            _ = sigterm.recv() => break,
            _ = sigint.recv() => break,
            result = listener.accept() => match result {
                Ok((stream, _)) => {
                    let conn = ids.fetch_add(1, Ordering::Relaxed);
                    let actor = actor.clone();
                    tokio::spawn(async move { handle_local(stream, conn, actor).await; });
                }
                Err(error) => {
                    eprintln!("ufi-bridge: accept failed: {error}");
                    tokio::time::sleep(Duration::from_millis(100)).await;
                }
            },
        }
    }
    let _ = fs::remove_file(&path);
    Ok(())
}

async fn handle_local(stream: UnixStream, conn: u64, actor: mpsc::Sender<Internal>) {
    let (rd, wr) = stream.into_split();
    let (out_tx, out_rx) = mpsc::channel::<String>(SUB_QUEUE);
    {
        let writer = write_loop(wr, out_rx);
        let reader = read_loop(rd, conn, &actor, &out_tx);
        tokio::pin!(writer);
        tokio::pin!(reader);
        tokio::select! {
            _ = &mut writer => {}
            _ = &mut reader => {}
        }
    }
    let _ = actor.send(Internal::Unsubscribe { conn }).await;
}

async fn write_loop(wr: OwnedWriteHalf, mut rx: mpsc::Receiver<String>) {
    let mut writer = BufWriter::new(wr);
    while let Some(line) = rx.recv().await {
        if writer.write_all(line.as_bytes()).await.is_err() {
            break;
        }
        if writer.write_all(b"\n").await.is_err() {
            break;
        }
        if writer.flush().await.is_err() {
            break;
        }
    }
    let _ = writer.shutdown().await;
}

async fn read_loop(
    rd: OwnedReadHalf,
    conn: u64,
    actor: &mpsc::Sender<Internal>,
    out_tx: &mpsc::Sender<String>,
) {
    let mut lines = BufReader::new(rd);
    let mut line = String::new();
    loop {
        line.clear();
        match lines.read_line(&mut line).await {
            Ok(0) | Err(_) => break,
            Ok(_) => {}
        }
        if line.len() > MAX_LOCAL_LINE {
            break;
        }
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        let Ok(request) = serde_json::from_str::<Value>(trimmed) else {
            if send_error(out_tx, "bad_json").await.is_err() {
                break;
            }
            continue;
        };
        match request.get("op").and_then(Value::as_str) {
            Some("subscribe") => {
                let topics = parse_topics(&request);
                if actor
                    .send(Internal::Subscribe {
                        conn,
                        topics,
                        out: out_tx.clone(),
                    })
                    .await
                    .is_err()
                {
                    break;
                }
            }
            Some("status") => {
                if actor
                    .send(Internal::StatusRequest { out: out_tx.clone() })
                    .await
                    .is_err()
                {
                    break;
                }
            }
            Some("command") => {
                if !handle_command_request(&request, actor, out_tx).await {
                    break;
                }
            }
            _ => {
                if send_error(out_tx, "unknown_op").await.is_err() {
                    break;
                }
            }
        }
    }
}

async fn handle_command_request(
    request: &Value,
    actor: &mpsc::Sender<Internal>,
    out_tx: &mpsc::Sender<String>,
) -> bool {
    let id = request.get("id").and_then(Value::as_u64);
    let name = request
        .get("name")
        .and_then(Value::as_str)
        .unwrap_or("")
        .to_string();
    let action = request
        .get("action")
        .and_then(Value::as_str)
        .unwrap_or("")
        .to_string();
    let timeout = command_timeout(&name);
    let command = CommandRequest {
        name,
        action,
        value: request.clone(),
    };
    let (reply_tx, reply_rx) = oneshot::channel();
    if actor
        .send(Internal::Command {
            request: command,
            reply: reply_tx,
        })
        .await
        .is_err()
    {
        return false;
    }
    let tx = out_tx.clone();
    tokio::spawn(async move {
        let outcome = match tokio::time::timeout(timeout, reply_rx).await {
            Ok(Ok(Ok(reply))) => Ok(reply),
            Ok(Ok(Err(error))) => Err(error),
            Ok(Err(_)) => Err("bridge_gone".to_string()),
            Err(_) => Err("timeout".to_string()),
        };
        let line = match outcome {
            Ok(reply) => result_line(id, reply),
            Err(error) => json!({"v": 1, "type": "result", "id": id, "ok": false, "error": error}),
        };
        let _ = tx.send(line.to_string()).await;
    });
    true
}

fn result_line(id: Option<u64>, reply: CommandReply) -> Value {
    let mut line = json!({"v": 1, "type": "result", "id": id, "ok": true});
    if !reply.message.is_empty() {
        line["message"] = json!(reply.message);
    }
    if let Some(preview) = reply.preview {
        line["preview"] = preview;
    }
    line
}

fn command_timeout(name: &str) -> Duration {
    if name == "esim" {
        ESIM_COMMAND_TIMEOUT
    } else {
        COMMAND_TIMEOUT
    }
}

async fn send_error(out_tx: &mpsc::Sender<String>, error: &str) -> Result<(), ()> {
    out_tx
        .send(json!({"v": 1, "type": "error", "error": error}).to_string())
        .await
        .map_err(|_| ())
}

fn parse_topics(request: &Value) -> Option<HashSet<String>> {
    let list = request.get("topics")?.as_array()?;
    let topics: HashSet<String> = list
        .iter()
        .filter_map(Value::as_str)
        .map(str::to_string)
        .collect();
    (!topics.is_empty()).then_some(topics)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::bridge::Bridge;
    use std::time::UNIX_EPOCH;

    #[test]
    fn topics_absent_or_empty_means_all() {
        assert!(parse_topics(&json!({})).is_none());
        assert!(parse_topics(&json!({"topics": []})).is_none());
        let topics = parse_topics(&json!({"topics": ["state", "sms_notice", 5]})).unwrap();
        assert_eq!(topics.len(), 2);
        assert!(topics.contains("state"));
        assert!(topics.contains("sms_notice"));
    }

    #[test]
    fn result_line_carries_message_and_preview() {
        let line = result_line(
            Some(3),
            CommandReply {
                message: "preview_ready".into(),
                preview: Some(json!({"iccid": "8986", "provider": "Carrier"})),
            },
        );
        assert_eq!(line["type"], "result");
        assert_eq!(line["id"], 3);
        assert_eq!(line["ok"], true);
        assert_eq!(line["message"], "preview_ready");
        assert_eq!(line["preview"]["iccid"], "8986");
        let empty = result_line(
            None,
            CommandReply {
                message: String::new(),
                preview: None,
            },
        );
        assert!(empty.get("message").is_none());
        assert!(empty.get("preview").is_none());
        assert_eq!(command_timeout("esim"), ESIM_COMMAND_TIMEOUT);
        assert_eq!(command_timeout("cell"), COMMAND_TIMEOUT);
    }

    fn parse(line: &str) -> Value {
        serde_json::from_str(line).unwrap()
    }

    async fn read_line(lines: &mut BufReader<OwnedReadHalf>) -> Value {
        let mut line = String::new();
        let n = tokio::time::timeout(Duration::from_secs(2), lines.read_line(&mut line))
            .await
            .expect("line timeout")
            .expect("read line");
        assert!(n > 0, "connection closed");
        parse(line.trim())
    }

    async fn connect(path: &str) -> UnixStream {
        for _ in 0..100 {
            if let Ok(stream) = UnixStream::connect(path).await {
                return stream;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        panic!("socket not listening: {path}");
    }

    #[tokio::test]
    async fn local_socket_speaks_subscribe_status_and_commands() {
        let nanos = std::time::SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let path = format!("/tmp/ufi-bridge-test-{}-{nanos}.sock", std::process::id());
        let (tx, rx) = mpsc::channel(32);
        let actor = tokio::spawn(Bridge::new("node-a".into()).run(rx));
        let server_path = path.clone();
        let server_tx = tx.clone();
        let server = tokio::spawn(async move { serve(server_path, server_tx).await });

        let stream = connect(&path).await;
        let (rd, mut wr) = stream.into_split();
        let mut lines = BufReader::new(rd);

        wr.write_all(b"{\"v\":1,\"op\":\"subscribe\",\"topics\":[\"state\"]}\n")
            .await
            .unwrap();
        let first = read_line(&mut lines).await;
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
        let second = read_line(&mut lines).await;
        assert_eq!(second["type"], "snapshot");
        assert_eq!(second["connected"], true);

        tx.send(Internal::HubFrame(json!({
            "type": "device_updated",
            "device": {"device_id": "node-a"},
        })))
        .await
        .unwrap();
        let third = read_line(&mut lines).await;
        assert_eq!(third["type"], "event");
        assert_eq!(third["topic"], "state");

        wr.write_all(b"{\"v\":1,\"op\":\"command\",\"id\":7,\"name\":\"cell\",\"action\":\"on\"}\n")
            .await
            .unwrap();
        let result = read_line(&mut lines).await;
        assert_eq!(result["type"], "result");
        assert_eq!(result["id"], 7);
        assert_eq!(result["ok"], false);
        assert_eq!(result["error"], "no_hub_session");

        server.abort();
        actor.abort();
        let _ = fs::remove_file(&path);
    }
}
