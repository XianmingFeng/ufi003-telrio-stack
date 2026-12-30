# UFI003 LED

此包用于重建已安装的状态灯程序。`ufi-led` 只负责 LED 状态机与灯效，通过本地 `ufi-bridge` 套接字（默认 `/run/ufi-bridge/hub.sock`）订阅 `state`、`sms_notice`、`call_notice` 主题，不再直接连接 Telrio Hub，也不再处理线路控制命令。`telrio-proto` 来自 Telrio v0.1.4、`telrio-amr-wb` 来自 Telrio v0.1.3，保留其许可证；上游为 https://github.com/xinvexo/telrio 。工具链为 Rust 1.100.1，运行目标为 Debian ARM64 Linux。配置中不含任何客户端令牌。

在包含 Cargo.toml 的目录执行以下命令。

```sh
rustup target add aarch64-unknown-linux-musl
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld cargo build --release --locked -p ufi-led --target aarch64-unknown-linux-musl
```

运行文件位于 target/aarch64-unknown-linux-musl/release/ufi-led。--test 在内存中检查逻辑，--net-check 仅查询网络。正常服务依赖本机 `ufi-bridge` 服务及其 Unix 套接字，目标节点 ID 默认取主机名（可用 `UFI_NODE_ID` 指定，仓库示例为 example-node）。输出不含短信正文与号码的网页运行状态 `/run/ufi-led/live.json`。没有拨号、发短信、拉取历史或线路控制的命令。修改后的源文件位于 ufi-led/src/main.rs。请勿在两个进程中使用同一 `UFI_BRIDGE_CLIENT_ID` 连接同一个 Hub。
