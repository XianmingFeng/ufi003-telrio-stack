// Local UFI003 status with a root-only channel for explicit radio/mode requests.
use serde::Deserialize;
use std::{
    fs, io,
    path::Path,
    sync::Arc,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use telrio_proto::{
    lanes::{LaneQueue, LinkReader},
    link::{self, Link, Role},
    ClientPlatform, ClientToHub, HubEndpoint, LinkTiming, RawWireFrame,
};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    net::{TcpStream, UnixStream},
    sync::mpsc,
    time::{sleep, timeout},
};
const HUB: &str = "127.0.0.1:9472";
const TARGET: &str = "example-node";
const NAMES: [&str; 3] = ["blue:", "green:wan", "red:"];
const ORIGINAL: [&str; 3] = ["phy0tx", "none", "mmc0"];
const LED: &str = "/sys/class/leds";
const STATUS: &str = "/run/ufi-led/status";
const DARK: &str = "/etc/ufi-led/dark";
fn sec(t: u64) -> Duration {
    Duration::from_secs(t)
}
fn ms(t: u64) -> Duration {
    Duration::from_millis(t)
}
fn now() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs()
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Line {
    Offline,
    NoSim,
    Probing,
    Searching,
    Retry,
    Attached,
    Ready,
    Active,
    Ringing,
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Net {
    Boot,
    NoWifi,
    NoTailnet,
    Online,
}
#[derive(Deserialize)]
struct Slot {
    #[serde(default)]
    iccid: String,
    state: String,
}
#[derive(Deserialize)]
struct SimLine {
    #[serde(default)]
    mode: String,
    #[serde(default)]
    access: String,
    #[serde(default)]
    last_error: String,
    #[serde(default)]
    mode_unavailable: String,
    #[serde(default)]
    imsi: String,
    registered: bool,
    stage: String,
}
#[derive(Deserialize)]
struct Call {
    direction: String,
    phase: String,
}
#[derive(Deserialize)]
struct Device {
    #[serde(default)]
    cellular_roaming: bool,
    device_id: String,
    online: bool,
    flight_mode: bool,
    cellular_service: bool,
    card_slot: Slot,
    lines: Vec<SimLine>,
    active_calls: Vec<Call>,
}
impl Device {
    fn line(&self) -> Line {
        if !self.online {
            return Line::Offline;
        }
        if self
            .active_calls
            .iter()
            .any(|c| c.phase == "ringing" && c.direction == "inbound")
        {
            return Line::Ringing;
        }
        if self.active_calls.iter().any(|c| c.phase == "active") {
            return Line::Active;
        }
        match self.card_slot.state.as_str() {
            "empty" | "fault" => return Line::NoSim,
            "no_hardware" => return Line::Offline,
            "probing" => return Line::Probing,
            "physical" | "euicc" => {}
            _ => return Line::Offline,
        }
        if self
            .lines
            .iter()
            .any(|l| l.registered && l.stage == "registered")
        {
            return Line::Ready;
        }
        if self.flight_mode || self.lines.iter().any(|l| l.stage == "retry") {
            return Line::Retry;
        }
        if self.cellular_service {
            Line::Attached
        } else {
            Line::Searching
        }
    }
}
#[derive(Deserialize)]
struct Sms {
    device_id: String,
    direction: String,
    timestamp_sec: u64,
}
#[derive(Deserialize)]
struct Update {
    req_id: Option<u64>,
    ok: Option<bool>,
    #[serde(rename = "type")]
    kind: String,
    #[serde(default)]
    devices: Vec<Device>,
    device: Option<Device>,
    device_id: Option<String>,
    call: Option<Call>,
    #[serde(default)]
    records: Vec<Sms>,
}
#[derive(Debug, PartialEq, Eq)]
enum Event {
    Status(Line),
    Sms,
    Replaced,
    Network(Net),
    Ignore,
}
fn event(x: Update, t: u64) -> Event {
    match x.kind.as_str() {
        "auth_ok" => Event::Status(
            x.devices
                .iter()
                .find(|d| d.device_id == TARGET)
                .map_or(Line::Offline, Device::line),
        ),
        "device_updated" => x
            .device
            .filter(|d| d.device_id == TARGET)
            .map_or(Event::Ignore, |d| Event::Status(d.line())),
        "incoming_call_ringing"
            if x.device_id.as_deref() == Some(TARGET)
                && x.call
                    .is_some_and(|c| c.direction == "inbound" && c.phase == "ringing") =>
        {
            Event::Status(Line::Ringing)
        }
        "sms_appended"
            if x.records.iter().any(|s| {
                s.device_id == TARGET && s.direction == "in" && t.abs_diff(s.timestamp_sec) < 300
            }) =>
        {
            Event::Sms
        }
        "session_replaced" => Event::Replaced,
        _ => Event::Ignore,
    }
}
type Tx = mpsc::Sender<Event>;
async fn connect(token: &str) -> Option<Link<TcpStream>> {
    let ep = HubEndpoint::parse(HUB).ok()?;
    let stream = TcpStream::connect(HUB).await.ok()?;
    let mut client = link::open(stream, &ep, Role::Client, token.as_bytes())
        .await
        .ok()?;
    let auth = ClientToHub::Auth {
        client_id: "example-node-local-led-v1".into(),
        client_name: "Example LED".into(),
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

const LIVE: &str = "/run/ufi-led/live.json";
const CONTROL: &str = "/run/ufi-led/control.sock";
fn snapshot(d: &Device) {
    let l = d.lines.iter().find(|l| l.registered).or(d.lines.first());
    let detail = l
        .map(|l| format!("{} {}", l.last_error, l.mode_unavailable).to_lowercase())
        .unwrap_or_default();
    let why = if l.is_some_and(|v| v.registered) {
        ""
    } else if detail.contains("refused") {
        "refused"
    } else if detail.contains("resolve") || detail.contains("lookup address") {
        "dns"
    } else if detail.contains("timed out") || detail.contains("timeout") {
        "timeout"
    } else if detail.contains("radio is off") {
        "radio"
    } else if detail.contains("denied") {
        "denied"
    } else if detail.contains("ike") {
        "ike"
    } else if detail.trim().is_empty() {
        ""
    } else {
        "retry"
    };
    let plmn = l
        .and_then(|x| x.imsi.get(0..5))
        .filter(|x| x.bytes().all(|b| b.is_ascii_digit()))
        .unwrap_or("");
    let json = serde_json::json!({"online":d.online,"service":d.cellular_service,"roaming":d.cellular_roaming,
       "slot":d.card_slot.state,"flight":d.flight_mode,"operator":plmn,"access":l.map(|v|&v.access),"mode":l.map(|v|&v.mode),
       "stage":l.map(|v|&v.stage),"registered":l.is_some_and(|v|v.registered),"issue":why,
       "calls":d.active_calls.iter().any(|c|c.phase!="ended")});
    let tmp = "/run/ufi-led/live.tmp";
    if fs::write(tmp, json.to_string()).is_ok() {
        let _ = fs::rename(tmp, LIVE);
    }
}
async fn session(token: &str, tx: &Tx) -> bool {
    let Ok(Some(Link {
        rd,
        wr,
        sealer,
        opener,
    })) = timeout(sec(5), connect(token)).await
    else {
        return false;
    };
    let (q, inbox) = LaneQueue::new(LinkTiming {
        ping_every: sec(5),
        silence_limit: sec(16),
        ..LinkTiming::default()
    });
    let queue = Arc::new(q);
    let writer = inbox.write_messages(&queue, wr, sealer);
    let mut frames = LinkReader::new(rd, opener);
    let read = async {
        let mut authed = false;

        let mut card = String::new();
        let mut busy = false;
        let _ = fs::remove_file(CONTROL);
        let Ok(sock) = tokio::net::UnixDatagram::bind(CONTROL) else {
            return false;
        };
        let mut buf = [0u8; 32];
        let mut pending = None;
        loop {
            let data = tokio::select! {
              r=frames.next(&queue)=>match r{Ok(Some(d))=>d,_=>break},
              Ok((n,addr))=sock.recv_from(&mut buf), if authed=>{
                  let Some(reply)=addr.as_pathname() else{continue};
                  if busy{let _=sock.send_to(b"busy",reply).await;continue}
                  let req_id=std::time::SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_micros() as u64;
                  let cmd=match &buf[..n]{
                     b"on"|b"off"=>ClientToHub::SetFlightMode{req_id,device_id:TARGET.into(),flight_mode:&buf[..n]==b"off"},
                     b"volte"|b"vowifi" if !card.is_empty()=>ClientToHub::SetLineMode{req_id,device_id:TARGET.into(),iccid:card.clone(),mode:if &buf[..n]==b"volte"{telrio_proto::LineAccessMode::Volte}else{telrio_proto::LineAccessMode::Vowifi}},
                     _=>{let _=sock.send_to(b"invalid",reply).await;continue}
                  };
                  if queue.send(&cmd){pending=Some((req_id,reply.to_owned()))}else{let _=sock.send_to(b"fail",reply).await;}
                  continue;
              }
            };

            let Ok(RawWireFrame::Control(buf)) = RawWireFrame::decode(&data) else {
                continue;
            };
            let Ok(update) = serde_json::from_slice::<Update>(&buf) else {
                return false;
            };
            if update.kind == "session_replaced" {
                return true;
            }
            if !authed && update.kind != "auth_ok" {
                return false;
            }
            authed = true;

            if update.kind == "cmd_ack"
                && pending
                    .as_ref()
                    .is_some_and(|(id, _)| Some(*id) == update.req_id)
            {
                let (_, to) = pending.take().unwrap();
                let response: &[u8] = if update.ok == Some(true) {
                    b"ok"
                } else {
                    b"fail"
                };
                let _ = sock.send_to(response, to).await;
            }
            if let Some(d) = update
                .devices
                .iter()
                .chain(update.device.iter())
                .find(|d| d.device_id == TARGET)
            {
                card = d.card_slot.iccid.clone();
                busy = d.active_calls.iter().any(|c| c.phase != "ended");
                snapshot(d);
            }
            let ev = event(update, now());
            if ev != Event::Ignore && tx.send(ev).await.is_err() {
                return true;
            }
        }
        false
    };
    tokio::select! { _=writer=>false, _=queue.liveness().expired()=>false, result=read=>result }
}
async fn observe(tx: Tx) {
    loop {
        let mut replaced = false;
        if let Ok(conf) = fs::read_to_string("/etc/telrio/hub.env") {
            if let Some(t) = conf
                .lines()
                .find_map(|l| l.strip_prefix("TELRIO_CLIENT_TOKEN="))
                .filter(|s| !s.is_empty())
            {
                replaced = session(t, &tx).await;
            }
        }
        let _ = fs::remove_file(LIVE);
        let _ = fs::remove_file(CONTROL);
        if tx
            .send(if replaced {
                Event::Replaced
            } else {
                Event::Status(Line::Offline)
            })
            .await
            .is_err()
        {
            return;
        }
        if replaced {
            return;
        }
        sleep(sec(3)).await;
    }
}

#[derive(Deserialize)]
struct TsStatus {
    #[serde(rename = "BackendState")]
    backend: String,
    #[serde(rename = "Self")]
    this: Option<TsPeer>,
}
#[derive(Deserialize)]
struct TsPeer {
    #[serde(rename = "Online")]
    online: bool,
}
fn ts_online(s: &[u8]) -> bool {
    serde_json::from_slice::<TsStatus>(s)
        .is_ok_and(|v| v.backend == "Running" && v.this.is_some_and(|p| p.online))
}
async fn tailnet() -> io::Result<bool> {
    let mut c = UnixStream::connect("/run/tailscale/tailscaled.sock").await?;
    c.write_all(b"GET /localapi/v0/status?peers=false HTTP/1.0\r\nHost: local-tailscaled.sock\r\nConnection: close\r\n\r\n").await?;
    let mut buf = Vec::new();
    c.take(131072).read_to_end(&mut buf).await?;
    let start = buf
        .windows(4)
        .position(|x| x == b"\r\n\r\n")
        .ok_or(io::ErrorKind::InvalidData)?
        + 4;
    if !buf[..start].starts_with(b"HTTP/1.0 200 ") && !buf[..start].starts_with(b"HTTP/1.1 200 ") {
        return Err(io::ErrorKind::PermissionDenied.into());
    }
    let body = &buf[start..];
    serde_json::from_slice::<TsStatus>(body).map_err(|_| io::ErrorKind::InvalidData)?;
    Ok(ts_online(body))
}
fn wifi() -> bool {
    let carrier = fs::read_to_string("/sys/class/net/wlan0/carrier").unwrap_or_default();
    carrier.trim() == "1"
        && fs::read_to_string("/proc/net/route")
            .unwrap_or_default()
            .lines()
            .any(|l| {
                let mut v = l.split_whitespace();
                v.next() == Some("wlan0") && v.next() == Some("00000000")
            })
}
async fn network(tx: Tx) {
    loop {
        let net = if !wifi() {
            Net::NoWifi
        } else if matches!(timeout(sec(2), tailnet()).await, Ok(Ok(true))) {
            Net::Online
        } else {
            Net::NoTailnet
        };
        if tx.send(Event::Network(net)).await.is_err() {
            return;
        }
        sleep(sec(5)).await;
    }
}
#[derive(Copy, Clone, Debug, PartialEq, Eq)]
enum Light {
    Dark,
    On,
    Slow,
    Fast,
}
use Light::*;
fn lamps(net: Net, line: Line, dark: bool, t: u64, sms: Option<u64>) -> [Light; 3] {
    if dark {
        return [Dark; 3];
    }
    let b = match net {
        Net::Boot => Fast,
        Net::NoWifi => Slow,
        Net::Online => On,
        Net::NoTailnet => {
            if matches!(t%2000,0..=159|350..=509) {
                On
            } else {
                Dark
            }
        }
    };
    let (g, r) = match line {
        Line::Ringing => {
            if t % 640 < 320 {
                (On, Dark)
            } else {
                (Dark, On)
            }
        }
        Line::Active => (Fast, Dark),
        Line::Offline | Line::Retry => (Dark, Fast),
        Line::NoSim => (Dark, On),
        _ if sms.is_some_and(|v| v < 1200) => {
            let v = sms.unwrap();
            (
                if matches!(v,160..=299|480..=619|800..=939) {
                    On
                } else {
                    Dark
                },
                Dark,
            )
        }
        Line::Ready => (On, Dark),
        Line::Attached => (Slow, Dark),
        Line::Probing | Line::Searching => (Dark, Slow),
    };
    [b, g, r]
}
fn write(i: usize, name: &str, s: &str) -> io::Result<()> {
    fs::write(format!("{}/{}/{}", LED, NAMES[i], name), s)
}
fn set(i: usize, v: Light) -> io::Result<()> {
    match v {
        Dark | On => {
            write(i, "trigger", "none")?;
            write(i, "brightness", if v == On { "1" } else { "0" })
        }
        Slow | Fast => {
            write(i, "trigger", "timer")?;
            let (on, off) = if v == Slow {
                ("240", "1760")
            } else {
                ("166", "167")
            };
            write(i, "delay_on", on)?;
            write(i, "delay_off", off)
        }
    }
}
fn restore() {
    for (i, name) in ORIGINAL.iter().enumerate() {
        let _ = set(i, Dark);
        let _ = write(i, "trigger", name);
    }
}
fn apply(prev: &mut [Option<Light>; 3], val: [Light; 3]) -> io::Result<()> {
    for off in [true, false] {
        for i in 0..3 {
            if (val[i] == Dark) == off && prev[i] != Some(val[i]) {
                set(i, val[i])?;
                prev[i] = Some(val[i]);
            }
        }
    }
    Ok(())
}
fn age(t: Instant) -> u64 {
    t.elapsed().as_millis() as u64
}
const DEMO: [(Net, Line); 9] = [
    (Net::Boot, Line::Searching),
    (Net::NoWifi, Line::NoSim),
    (Net::NoTailnet, Line::Attached),
    (Net::Online, Line::Ready),
    (Net::Online, Line::Ringing),
    (Net::Online, Line::Active),
    (Net::Online, Line::Ready),
    (Net::Online, Line::Retry),
    (Net::Online, Line::Ready),
];
async fn monitor() -> io::Result<()> {
    use tokio::signal::unix::{signal, SignalKind};
    let mut stop = signal(SignalKind::terminate())?;
    let mut intr = signal(SignalKind::interrupt())?;
    let mut control = signal(SignalKind::hangup())?;
    let mut test = signal(SignalKind::user_defined1())?;
    let (tx, mut rx) = mpsc::channel(16);
    tokio::spawn(observe(tx.clone()));
    tokio::spawn(network(tx));
    let start = Instant::now();
    let mut line = Line::Offline;
    let mut net = Net::NoWifi;
    let mut night = Path::new(DARK).exists();
    let mut replaced = false;
    let mut sms = None;
    let mut demo = None;
    let mut prev = [None; 3];
    let mut last = String::new();
    let mut boot = true;
    loop {
        let t = age(start);
        if t >= 18000 || (t >= 4000 && line != Line::Offline) {
            boot = false
        }
        let mut n = if boot { Net::Boot } else { net };
        let mut s = line;
        let mut pulse = sms.map(age).filter(|v| *v < 1200);
        let mut dtime = t;
        if let Some(begin) = demo {
            let elapsed = age(begin);
            let k = (elapsed / 3000) as usize;
            if k >= DEMO.len() || night || matches!(line, Line::Active | Line::Ringing) {
                demo = None;
            } else {
                (n, s) = DEMO[k];
                dtime = elapsed % 3000;
                pulse = (k == 6 && dtime < 1200).then_some(dtime);
            }
        }
        let is_demo = demo.is_some();
        let mut lights = lamps(n, s, night, dtime, pulse);
        if !is_demo && boot && line == Line::Offline && !replaced {
            lights[2] = Dark
        }
        apply(&mut prev, lights)?;
        let status = format!(
            "network={n:?}\nline={s:?}\nnight={night}\ndemo={is_demo}\ncli_slot_busy={replaced}\n"
        );
        if status != last {
            fs::write("/run/ufi-led/status.tmp", &status)?;
            fs::rename("/run/ufi-led/status.tmp", STATUS)?;
            last = status;
        }
        let delay = if !night
            && (n == Net::NoTailnet || s == Line::Ringing || pulse.is_some() || is_demo)
        {
            ms(40)
        } else if boot {
            ms(250)
        } else {
            sec(5)
        };
        tokio::select! {
            _=stop.recv()=>break,
            _=intr.recv()=>break,
            _=control.recv()=>{night=Path::new(DARK).exists();demo=None;sms=None;},
            _=test.recv()=>{if !night{demo=Some(Instant::now());}},
            ev=rx.recv()=>match ev{
                Some(Event::Network(value))=>net=value,
                Some(Event::Status(value))=>line=settle(line,value),
                Some(Event::Sms)=>{if !night && !matches!(line,Line::Ringing|Line::Active){sms=Some(Instant::now())}},
                Some(Event::Replaced)=>{line=Line::Offline;replaced=true;},
                Some(Event::Ignore)=>{},
                None=>return Err(io::ErrorKind::BrokenPipe.into()),
            },
            _=sleep(delay)=>{}
        }
    }
    Ok(())
}
#[tokio::main(flavor = "current_thread")]
async fn main() -> io::Result<()> {
    match std::env::args().nth(1).as_deref() {
        Some("--restore") => {
            restore();
            Ok(())
        }
        Some("--net-check") => {
            println!(
                "wifi={} tailnet={:?}",
                wifi(),
                timeout(sec(3), tailnet()).await
            );
            Ok(())
        }
        Some("--test") => {
            checks();
            println!("status and pattern checks passed");
            Ok(())
        }
        None => {
            let result = monitor().await;
            restore();
            result
        }
        _ => Err(io::ErrorKind::InvalidInput.into()),
    }
}
// An empty UFI003 periodically rechecks the tray. Keep the no-card signal
// until there is a definite result, never hold a registered or live-call state.
fn settle(old: Line, next: Line) -> Line {
    if old == Line::NoSim && next == Line::Probing {
        Line::NoSim
    } else {
        next
    }
}
fn checks() {
    assert_eq!(settle(Line::NoSim, Line::Probing), Line::NoSim);
    assert_eq!(settle(Line::NoSim, Line::Searching), Line::Searching);
    assert_eq!(settle(Line::Ready, Line::Probing), Line::Probing);
    let mut d = Device {
        device_id: TARGET.into(),
        online: true,
        flight_mode: false,
        cellular_service: false,
        cellular_roaming: false,
        card_slot: Slot {
            state: "empty".into(),
            iccid: String::new(),
        },
        lines: vec![],
        active_calls: vec![],
    };
    assert_eq!(d.line(), Line::NoSim);
    d.card_slot.state = "physical".into();
    assert_eq!(d.line(), Line::Searching);
    d.cellular_service = true;
    assert_eq!(d.line(), Line::Attached);
    d.lines.push(SimLine {
        registered: false,
        stage: "retry".into(),
        mode: String::new(),
        access: String::new(),
        last_error: String::new(),
        mode_unavailable: String::new(),
        imsi: String::new(),
    });
    assert_eq!(d.line(), Line::Retry);
    d.lines[0] = SimLine {
        registered: true,
        stage: "registered".into(),
        mode: String::new(),
        access: String::new(),
        last_error: String::new(),
        mode_unavailable: String::new(),
        imsi: String::new(),
    };
    assert_eq!(d.line(), Line::Ready);
    d.active_calls.push(Call {
        direction: "outbound".into(),
        phase: "ringing".into(),
    });
    assert_eq!(d.line(), Line::Ready);
    d.active_calls[0].direction = "inbound".into();
    assert_eq!(d.line(), Line::Ringing);
    d.active_calls[0].phase = "active".into();
    assert_eq!(d.line(), Line::Active);
    d.online = false;
    assert_eq!(d.line(), Line::Offline);
    use serde_json::json;
    for (dir, t, exp) in [
        ("in", 980, Event::Sms),
        ("in", 20, Event::Ignore),
        ("out", 999, Event::Ignore),
    ] {
        let upd = json!({"type":"sms_appended","records":[{"direction":dir,"timestamp_sec":t,"device_id":TARGET}]});
        assert_eq!(event(serde_json::from_value(upd).unwrap(), 1000), exp);
    }
    for (net, line) in DEMO {
        assert_eq!(lamps(net, line, true, 300, None), [Dark; 3]);
        for t in 0..2000 {
            let [_, g, r] = lamps(net, line, false, t, None);
            assert!(g == Dark || r == Dark)
        }
    }
    assert_eq!(
        lamps(Net::NoWifi, Line::NoSim, false, 0, None),
        [Slow, Dark, On]
    );
    assert_eq!(
        lamps(Net::Online, Line::Active, false, 0, Some(160)),
        [On, Fast, Dark]
    );
    assert_eq!(
        lamps(Net::Online, Line::Ready, false, 0, None),
        [On, On, Dark]
    );
    assert_eq!(
        lamps(Net::Online, Line::Ringing, false, 0, None),
        [On, On, Dark]
    );
    assert_eq!(
        lamps(Net::Online, Line::Ringing, false, 320, None),
        [On, Dark, On]
    );
    let pulses = |index: usize| {
        (1..=2000u64)
            .filter(|&t| {
                let frame = |n: u64| lamps(Net::NoTailnet, Line::Ready, false, n, Some(n))[index];
                frame(t - 1) == On && frame(t) == Dark
            })
            .count()
    };
    assert_eq!(pulses(0), 2);
    assert_eq!(pulses(1), 3);
    assert!(ts_online(
        br#"{"BackendState":"Running","Self":{"Online":true}}"#
    ));
    assert!(!ts_online(
        br#"{"BackendState":"NeedsLogin","Self":{"Online":false}}"#
    ));
}
#[test]
fn test_states() {
    checks()
}
