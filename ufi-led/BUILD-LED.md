# UFI003 LED

此包用于重建已安装的状态灯程序。使用 Telrio v0.1.3 的 telrio-proto 和 telrio-amr-wb，保留其许可证。上游为 https://github.com/xinvexo/telrio/tree/v0.1.3 。已将 Cargo 工作区缩减至指示灯及两个依赖 crate。工具链为 Rust 1.100.1，运行目标为 Debian ARM64 Linux。配置中不含任何客户端令牌。

在包含 Cargo.toml 的目录执行以下命令。

```sh
rustup target add aarch64-unknown-linux-musl
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld cargo build --release --locked -p ufi-led --target aarch64-unknown-linux-musl
```

运行文件位于 target/aarch64-unknown-linux-musl/release/ufi-led。--test 在内存中检查逻辑，--net-check 仅查询网络。正常服务依赖本机 127.0.0.1:9472 上的 Telrio Hub、/etc/telrio/hub.env 中的客户端令牌，以及名为 example-node 的节点（按实际 Telrio 节点 ID 替换）。通过 telrio-proto 连接 Hub，输出不含号码的网页运行状态。另有本机受限 Unix 套接字，仅处理用户明确提交的蜂窝无线电开关、VolTE / VoWiFi 偏好命令。没有拨号、发短信或拉取历史的命令。修改后的源文件位于 ufi-led/src/main.rs。请勿在服务运行时另行开启同 ID 的客户端。
