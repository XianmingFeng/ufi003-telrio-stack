// Verify a Telrio Hub handshake with the client token from hub.env.
// Usage: TELRIO_VERIFY_ADDR=100.x.y.z:9472 cargo run --example verify_tail -- /path/to/hub.env
use std::time::Duration;
use telrio_proto::{
    link::{self, Role},
    HubEndpoint,
};
use tokio::net::TcpStream;

#[tokio::main(flavor = "current_thread")]
async fn main() {
    let addr = std::env::var("TELRIO_VERIFY_ADDR").unwrap_or_else(|_| "127.0.0.1:9472".into());
    let path = std::env::args().nth(1).expect("usage: verify_tail <hub.env>");
    let cfg = std::fs::read_to_string(path).expect("cannot read hub.env");
    let token = cfg
        .lines()
        .find_map(|line| line.strip_prefix("TELRIO_CLIENT_TOKEN="))
        .expect("TELRIO_CLIENT_TOKEN missing from hub.env")
        .trim();
    assert_eq!(token.len(), 64, "token must be 64 hex characters");
    let ep = HubEndpoint::parse(&addr).expect("invalid hub address");
    let work = async {
        let tcp = TcpStream::connect(&addr).await.expect("cannot connect to hub");
        let _link = link::open(tcp, &ep, Role::Client, token.as_bytes())
            .await
            .expect("Telrio Hub handshake failed");
        println!("Telrio verified over {addr} with client token; no client slot requested");
    };
    tokio::time::timeout(Duration::from_secs(10), work)
        .await
        .expect("handshake timed out");
}
