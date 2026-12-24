# UFI003 状态灯服务（ufi-led）

`ufi-led` 读取 Wi-Fi/Tailscale 状态与 `ufi-bridge` 提供的 Telrio Hub 设备事件，把 UFI003_MB_V02 上的三路 LED（`blue:`、`green:wan`、`red:`）变成两颗可一眼判读的状态灯：

- **蓝灯**：Wi-Fi 与 Tailscale（Boot 快闪、NoWifi 慢闪、NoTailnet 双闪、Online 常亮）；
- **红绿灯**：SIM、驻网、IMS、来电、通话、新短信。

它只订阅本地桥接器 `/run/ufi-bridge/hub.sock` 的 `state`、`sms_notice`、`call_notice` 主题，不直接连接 Telrio Hub，不接触短信正文和号码；状态写入 `/run/ufi-led/status`、`/run/ufi-led/live.json`。线路控制命令（`on`/`off`/`volte`/`vowifi`）已从 `ufi-led` 移到 `ufi-bridge`，由 `ufi-web` 直接发往桥接器。

## 目录

```
ufi-led/
├── Cargo.toml / Cargo.lock      # ufi-led 及其依赖；telrio-proto 供 ufi-bridge 路径引用
├── ufi-led/src/main.rs          # 状态灯实现（状态机、灯效、桥接器订阅）
├── crates/telrio-proto/         # 来自 Telrio v0.1.3（Apache-2.0），ufi-bridge 使用
├── crates/telrio-amr-wb/        # 来自 Telrio v0.1.3（Apache-2.0，含 NOTICE）
├── ufi-led.service              # systemd 服务（只允许写 LED 与 /run/ufi-led）
├── ufi-ledctl                   # status|on|off|demo
├── install.sh                   # 设备端暂存目录 /root/ufi-led-stage 安装脚本
├── verify-led.sh                # 实机夜间模式与 27 秒演示采样脚本
├── BUILD-LED.md                 # 打包说明
└── LICENSE                      # Apache-2.0（上游）
```

## 构建

依赖 Rust 1.100.1（或兼容版本）与 `aarch64-unknown-linux-musl` 目标：

```sh
rustup target add aarch64-unknown-linux-musl
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld \
  cargo build --release --locked -p ufi-led --target aarch64-unknown-linux-musl
```

产物：`target/aarch64-unknown-linux-musl/release/ufi-led`（release 配置 `lto = "fat"`、`strip = "symbols"`、`panic = "abort"`）。

实机自检：

```sh
./ufi-led --test       # 内存中跑全部状态机、灯效与本地消息解析断言
./ufi-led --net-check  # 仅查询当前 Wi-Fi/Tailscale 状态
./ufi-led --restore    # 恢复原厂 LED 触发器，可配合 ExecStopPost
```

## 运行依赖与状态文件

- 需要 `ufi-bridge` 运行并创建 `/run/ufi-bridge/hub.sock`；目标节点 ID 默认取主机名，可用环境变量 `UFI_NODE_ID` 覆盖；桥接器套接字路径可用 `UFI_BRIDGE_SOCKET` 覆盖；
- 读取 `/sys/class/leds/{blue:,green:wan,red:}` 的 `trigger`/`brightness`/`delay_on`/`delay_off`；
- 需要访问 `/run/tailscale/tailscaled.sock` 查询本地状态；
- 输出文件：`/run/ufi-led/status`、`/run/ufi-led/live.json`（RuntimeDirectory `/run/ufi-led`，0700）；
- 夜间模式标志：`/etc/ufi-led/dark`；`ufi-ledctl off` 写入、`on` 删除，重启后保持；
- 原厂触发器为 `phy0tx` / `none` / `mmc0`，停止服务时由 `ExecStopPost` 恢复。

`ufi-led.service` 的沙箱：`ProtectSystem=strict`、`ReadWritePaths=/sys/devices/platform/leds/leds /run/ufi-led`、`PrivateDevices=yes`、`CapabilityBoundingSet=`（空）、`RestrictAddressFamilies=AF_UNIX`、`TasksMax=8`、`LimitCORE=0`。

## 安装

设备端把二进制 `ufi-led`、`SHA256SUMS`、`ufi-led.service`、`ufi-ledctl`、`install.sh` 放入 `/root/ufi-led-stage`，然后执行：

```sh
sh /root/ufi-led-stage/install.sh
```

脚本会校验主机名（默认期望 `example-node`，可用 `TARGET_HOST` 覆盖）、设备树含 `UFI003`、尚未安装、`/etc/telrio/hub.env` 可读，校验 `SHA256SUMS` 并运行 `./ufi-led --test`，然后安装到 `/usr/local/lib/ufi-led/ufi-led`、`/usr/local/sbin/ufi-ledctl`、`/etc/systemd/system/ufi-led.service` 并启动。首次安装应先在设备上安装并启动 [`../ufi-bridge/`](../ufi-bridge/)。

从旧版直连 Hub 的 `ufi-led` 升级时，先停止旧 `ufi-led`，再安装并启动 `ufi-bridge`，最后安装新版 `ufi-led` 并启动；两个使用相同 `client_id` 的 Hub 客户端不应同时运行。

## 灯效速查

| 蓝灯 | 含义 |
|---|---|
| 快闪（亮 166 ms / 灭 167 ms） | 灯控启动，等待系统与服务就绪 |
| 慢闪（亮 240 ms / 灭 1760 ms） | wlan0 无连接或无 IPv4 默认路由 |
| 每 2 秒连闪两次（160 ms + 190 ms 间隔 + 160 ms） | 已连 Wi-Fi，Tailscale 未登录、未上线或本地状态不可用 |
| 常亮 | 已连 Wi-Fi，Tailscale `Running` 且 `Online=true` |

| 红绿灯 | 含义 |
|---|---|
| 红色常亮 | 未插卡或读卡失败 |
| 红色慢闪 | 探测卡、等待蜂窝驻网 |
| 红色快闪 | Hub/Node 离线、无基带、线路注册重试、飞行模式，或灯控失去 Hub 会话 |
| 绿色慢闪 | 有蜂窝服务，IMS 尚未注册 |
| 绿色常亮 | 至少一条线路完成 IMS 注册 |
| 红绿交替（每 320 ms） | 有呼入电话正在响铃 |
| 绿色快闪 | 通话已接通 |
| 绿色短闪 3 次（1.2 s 内） | 收到新短信（来电/通话优先；不保存号码与正文） |

优先级：呼入/通话 > 新短信三闪 > 线路状态；无卡复查期间保持红色常亮。夜间模式熄灭全部三灯，不中断服务。若其他客户端接管了 CLI 登录位，桥接器会报告 `replaced=true`，状态文件显示 `cli_slot_busy=true`，灯控停止抢回。

## 许可

Apache License 2.0。`crates/telrio-proto` 与 `crates/telrio-amr-wb` 来自 Telrio v0.1.3；`crates/telrio-amr-wb` 包含来自 opencore-amr / vo-amrwbenc 的代码，声明见 `crates/telrio-amr-wb/NOTICE` 与仓库根目录 `NOTICE`。
