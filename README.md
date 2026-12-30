# ufi003-telrio-stack

把 UFI003_MB_V02（MSM8916 4G 随身 WiFi 棒子）改造成长期在线的 Telrio VoLTE 节点时写的一套配套组件：Go 管理面板、Rust Hub 事件桥、Rust 状态灯服务、Bark 短信推送、Tailscale 看门狗，以及 Telrio Node 冷启动修复补丁。

目标环境：Debian 13.1 ARM64（Linux `6.12.49-msm8916-g93a71ee9468d`）、Telrio v0.1.4、Tailscale 1.106.6，设备主机名示例为 `example-node`（按实际环境替换）。

## 组成

| 目录 | 语言 | 作用 |
|---|---|---|
| [`ufi-web/`](ufi-web/) | Go | 单文件管理面板：状态总览、Wi-Fi 管理、蜂窝线路与 VoLTE/VoWiFi 切换、eSIM 管理（eUICC 配置列表、激活码预览/安装、切换/重命名/删除与安装进度）、服务控制、改密；线路控制与 eSIM 命令经 `ufi-bridge` 发送。静态资源嵌入二进制；含 `ufi-guard` nftables 规则和 systemd unit |
| [`ufi-bridge/`](ufi-bridge/) | Rust | Telrio Hub 本地桥：唯一占用 CLI 登录位的进程，连接 Hub 并通过 Unix 套接字按主题分发快照、设备/通话/短信事件，同时代理 `on`/`off`/`volte`/`vowifi` 线路命令与 eSIM `preview`/`install`/`switch`/`rename`/`delete` 操作 |
| [`ufi-led/`](ufi-led/) | Rust | 双色状态灯服务：蓝灯显示 Wi-Fi/Tailscale，红绿灯显示 SIM、驻网、IMS、来电、通话与短信；订阅 `ufi-bridge` 的脱敏事件，不直接连 Hub，不读写短信正文 |
| [`tailscale-watchdog/`](tailscale-watchdog/) | shell + systemd | 每分钟检查 `tailscale status`，连续 3 次异常且距上次重启超过 10 分钟时重启 `tailscaled`；Wi-Fi 断开或需要人工登录的状态不触发重启 |
| [`ufi-bark/`](ufi-bark/) | Go | 独立短信 Bark 推送：订阅 `ufi-bridge` 的短信事件并即时推送，保留 `sms.jsonl` 定时扫描补漏；带持久化去重、待发队列与退避重试 |
| [`patches/`](patches/) | diff + sh | Telrio 补丁集与构建脚本：`telrio-node-probe-radio.patch`（v0.1.3/v0.1.4 冷启动 `CFUN=4` 自动开无线电并保留 VoLTE 偏好）、`telrio-hub-multi-cli.patch`（单 Hub 多节点时允许多个 Cli 桥接器同时在线）；`build-telrio.sh` 自动下载新版本源码、打全部补丁并交叉编译 |

各组件目录下的 README 说明了构建、配置与部署方式。

## 各组件速览

### ufi-web

- 单二进制，无第三方 Go 依赖（`go 1.25`，用 Go 1.27.5 构建），静态资源 `//go:embed` 进可执行文件。
- 监听 `127.0.0.1:8180`（HTTP）和 `0.0.0.0:8443`（TLS，自签 ECDSA P-256），由 `ufi-guard` 限制来源；Tailscale Serve 把 Tailnet 的 443 反代到 8180（需要 `/etc/ufi-web/serve-name` 写入完整 MagicDNS 域名）。
- 认证：`admin` 独立凭据，PBKDF2-SHA256 65,536 次迭代（兼容旧 600,000 次 48 字节格式并自动升级），30 天持久会话存 `/var/lib/ufi-web/sessions.json`，改密清空全部会话。
- 状态读取用 stale-while-revalidate 缓存（服务 10 s、Wi-Fi 20 s、信号 60 s），冷请求立即返回旧值并带 `stale:true`；静态资源预压缩 gzip + ETag/304，版本化 URL 长缓存。
- 系统服务表包含 `ufi-bridge`、`ufi-led`、`ufi-bark` 等组件，支持状态/内存/运行时长展示与重启；总览与服务页显示短信 Bark 推送卡片（Key 是否配置、通知设备数、待发队列、服务器/分组，不返回 Key 内容）。
- “设置”页集中管理各项配置：短信 Bark 推送（服务器、分组、级别、标题、铃声、轮询/重试/队列参数；已添加 Key 以首尾保留、中间打码形式列出，可逐项勾选删除或追加新 Key，接口不返回完整 Key）、事件桥（客户端显示名、重连间隔，其余只读展示）、管理台 / Tailscale（Serve 域名、登录主机名）、系统时间（时区下拉选择、NTP）；同时展示指示灯夜间模式与系统固定配置；保存后自动重启对应服务。
- “eSIM”页（需 Telrio v0.1.4）：显示 eUICC 的 EID、当前激活配置与配置文件列表，支持添加 eSIM（SM-DP+ 地址 / 完整 `LPA:1$…` 激活码 / 可选确认码，先预览再安装并轮询写入进度）、切换、重命名与删除；接口 `GET/POST /api/esim` 从 `ufi-bridge` 快照读取状态并经其 `esim` 命令转发到 Hub 的 `ClientToHub::Esim`。非 eUICC 卡槽仅显示卡槽状态。
- 不提供拨号、短信、普通蜂窝上网功能；面板只暴露明确、有限的操作。

构建与测试：

```sh
cd ufi-web/app
go vet ./...
go test ./...
go test -race ./...
sh build.sh          # 生成 ../ufi-web 和 ../WEB.SHA
```

部署（详见 [`ufi-web/README.md`](ufi-web/README.md) 与 [`ufi-web/deploy/`](ufi-web/deploy/)）：

1. 先把 `ufi-guard.nft` 装到 `/etc/ufi-web/ufi-guard.nft`，`ufi-guard.service` 装到 `/etc/systemd/system/` 并 `systemctl enable --now ufi-guard.service`；
2. 把 `ufi-web`、`WEB.SHA`、`ufi-web.service`、`ufi-guard.nft`、`ufi-guard.service`、`install` 暂存到设备 `/root/ufi-web-stage`，执行 `sh install`；
3. 首次启动会在 `/etc/ufi-web/admin` 生成初始管理密码（已存在则沿用），并生成 `panel.key` / `panel.crt`；
4. 把 Tailnet FQDN 写入 `/etc/ufi-web/serve-name`，重启 `ufi-web`。

### ufi-bridge

- 唯一以 `ClientPlatform::Cli` 连接 Telrio Hub 的本机进程，默认 `client_id` 为 `<target>-local-led-v1`（`<target>` 默认取主机名，可用 `UFI_NODE_ID` 覆盖），沿用原 `ufi-led` 的 CLI 槽位身份。单 Hub 多节点时，各节点棒子的桥接器通过 `hub_addr` 连到同一个 Hub，需 Hub 端应用 `patches/telrio-hub-multi-cli.patch`。
- 在 `/run/ufi-bridge/hub.sock`（0700 目录、0600 套接字）提供 NDJSON 协议：`subscribe` 订阅主题（`state`、`sms`、`sms_notice`、`calls`、`call_notice`）、`status` 查询当前快照、`command` 发送 `cell`（`on`/`off`/`volte`/`vowifi`）线路命令与 `esim`（`preview`/`install`/`switch`/`rename`/`delete`）eSIM 命令，并回传 `CmdAck` 的 `message` 与 `preview`。
- 维护 `auth_ok` / `device_updated` / `hub_updated` 状态快照，新订阅者先收到快照再收实时事件；Hub 断开时广播 `status.connected=false`，被手动接管 CLI 槽位时标记 `replaced=true` 并停止重连。
- 事件只做实时的主题分发，不保存历史；短信持久记录仍以 Telrio Node 的 `/srv/node-data/telrio/node/sms.jsonl` 为准。
- 可选配置文件 `/etc/ufi-bridge/config.json`（支持 `hub_addr`、`hub_env`、`socket`、`target`、`client_id`、`client_name`、`reconnect_secs`）；优先级为环境变量 > 配置文件 > 默认值。管理台“设置”页写入 `client_name` 与 `reconnect_secs` 并重启服务。

构建与测试：

```sh
cd ufi-bridge
cargo test --locked --offline
sh build.sh      # 生成 ./ufi-bridge 与 ./BRIDGE.SHA（aarch64-unknown-linux-musl）
```

设备端把 `ufi-bridge`、`BRIDGE.SHA`、`ufi-bridge.service`、`install` 放进 `/root/ufi-bridge-stage`，执行 `TARGET_HOST=<主机名> sh /root/ufi-bridge-stage/install`。从旧版直连 Hub 的 `ufi-led` 升级时先停止旧 `ufi-led`，再启动 `ufi-bridge` 并安装新版 `ufi-led`，避免两个相同 `client_id` 的客户端互相替换会话。详见 [`ufi-bridge/README.md`](ufi-bridge/README.md)。

### ufi-led

- 裁剪后的 Cargo 工作区，包含 `ufi-led` 与上游依赖 crate（`telrio-proto` 来自 Telrio v0.1.4、`telrio-amr-wb` 来自 Telrio v0.1.3，Apache-2.0）；`ufi-led` 自身只依赖 tokio/serde，`telrio-proto` 供 `ufi-bridge` 通过路径引用。
- 状态机、灯效、夜间模式、短信三闪、来电交替、通话快闪与桥接器订阅/重连都在 `ufi-led/ufi-led/src/main.rs`；只订阅 `state`、`sms_notice`、`call_notice` 三个脱敏主题，不再直接连接 Hub，也不再提供 `control.sock`。
- 运行文件：`/run/ufi-led/status`、`/run/ufi-led/live.json`；夜间标志 `/etc/ufi-led/dark`。

构建：

```sh
cd ufi-led
rustup target add aarch64-unknown-linux-musl
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld \
  cargo build --release --locked -p ufi-led --target aarch64-unknown-linux-musl
```

产物在 `target/aarch64-unknown-linux-musl/release/ufi-led`。设备端运行 `./ufi-led --test` 做内存自检，`--net-check` 只查网络；安装脚本见 [`ufi-led/install.sh`](ufi-led/install.sh)（expected `/root/ufi-led-stage` 内有二进制、`SHA256SUMS`、`ufi-led.service`、`ufi-ledctl`、`install.sh`）。灯效速查见 [`ufi-led/README.md`](ufi-led/README.md)。

### ufi-bark

- 独立于 `ufi-led` / `ufi-web` 的小型 Go 服务，不占用 Telrio Hub 登录位，也不需要 Tailscale 在线；通过 Bark 服务器把短信推到 iPhone / Apple Watch。单 Hub 多节点时用 `device_id`（默认主机名）只处理本机设备的桥接短信事件。
- 订阅 `ufi-bridge` 的 `sms` 主题即时接收 `sms_appended`，只处理 `direction == "in"`；同时按 `poll_ms` 扫描 Telrio Node 的 `/srv/node-data/telrio/node/sms.jsonl` 作为桥接器断开、重启或事件遗漏时的补漏，两条路径共用持久化 `seen` 去重（按 `remote_id`），首次启动跳过已有历史。
- 推送失败进入持久化待发队列（`/var/lib/ufi-bark/state.json`），按 2/4/8/16/32/60 秒退避重试；节点重写日志时自动重读并避免重复。
- 配置 `/etc/ufi-bark/config.json`：`server`、`device_key` 或 `device_keys`、`group`、`level`、`sound`、`title`、`bridge_socket` 等，模板见 [`ufi-bark/deploy/config.example.json`](ufi-bark/deploy/config.example.json)。

```sh
cd ufi-bark/app
go vet ./... && go test ./... && go test -race ./...
sh build.sh      # 生成 ../ufi-bark 与 ../BARK.SHA
```

设备端把二进制、校验文件、`ufi-bark.service`、`config.example.json`、`install` 放到 `/root/ufi-bark-stage`，执行 `TARGET_HOST=<主机名> sh install`；之后在 `/etc/ufi-bark/config.json` 填 Bark Key，运行 `ufi-bark -config /etc/ufi-bark/config.json -test` 验证。详见 [`ufi-bark/README.md`](ufi-bark/README.md)。

### tailscale-watchdog

- `tailscale-watchdog.timer`：开机 90 秒后启动，每 60 秒一次，精度 5 秒。
- 判定：`wlan0` 无 IPv4 默认路由 → 清零；`tailscale status --json --peers=false` 超时或失败 → 计一次失败；`Running` + `Self.Online=true` → 清零；`NeedsLogin`/`Stopped`/`Starting`/`NoState`/`NeedsMachineAuth` → 清零等待人工；其余连续 3 次失败且距上次重启 ≥ 600 秒时 `systemctl restart tailscaled.service`。
- 状态目录 `/run/tailscale-watchdog/`；日志 `journalctl -u tailscale-watchdog`。

测试与安装：

```sh
sh tailscale-watchdog/test.sh
# 设备端：/root/ts-watchdog-stage 放脚本、unit、install.sh、SHA256SUMS 后
sh /root/ts-watchdog-stage/install.sh
```

### patches/telrio-node-probe-radio.patch

针对 Telrio v0.1.3 / v0.1.4 `crates/telrio-node/src/ims/sim.rs` 的 `probe_radio()`（v0.1.4 上游仍未包含冷启动 `CFUN=4` 恢复）。当持久化 `flight_mode=false` 时，把冷启动基带上报的 `Radio::Off`（CFUN=0）和 `Radio::Flight`（CFUN=4 / QMI DMS mode 1）都恢复为 `Radio::On`；用户主动选择的飞行模式（`asked=true`）和运行时 `watch()` 两次确认逻辑不变。

在 Telrio v0.1.3 或 v0.1.4 源码树中应用：

```sh
patch -p1 < /path/to/ufi003-telrio-stack/patches/telrio-node-probe-radio.patch
cargo test -p telrio-node --lib
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld \
  cargo build --release --locked -p telrio-node --bin telrio-node --target aarch64-unknown-linux-musl
```

补丁与部署说明见 [`patches/README.md`](patches/README.md)。在 UFI003_CT 基带上，冷启动默认 `CFUN=4`；没有该补丁时 Telrio 会把无线电保持关闭，清空 `home_volte` 并回退到 VoWiFi，而部分漫游 SIM 的 ePDG 域名会解析到 `127.0.0.1`，造成 IMS 无限重试。

## 部署注意

- 这些脚本面向 UFI003_MB_V02 硬件（示例主机名 `example-node`、`/dev/mmcblk0p23` 挂 `/srv/node-data`、LED 名 `blue:`/`green:wan`/`red:`、Telrio 节点名示例 `example-node`）。部署前按实际环境修改主机名/节点 ID 与校验条件。
- 所有凭据（`/etc/telrio/*.env`、`/etc/ufi-web/admin`、`/var/lib/ufi-web/admin.hash`、`/var/lib/ufi-web/sessions.json`、`/etc/ufi-web/panel.key`）都在设备上生成，仓库不包含任何密码、令牌或 SIM 标识。
- `install` 脚本按暂存目录 `/root/*-stage` 工作：先在 Mac 上用 `scp` / ADB 推送对应文件与 `SHA256SUMS`（或 `BRIDGE.SHA` / `WEB.SHA` / `BARK.SHA`），再执行。它们会拒绝在错误主机或缺少前置服务时运行。
- `ufi-web` 的管理端口不直接暴露公网：`ufi-guard.panel` 只允许回环、私网 `wlan0`/`usb0` 和 `tailscale0` `100.64.0.0/10`；`Telrio` 的 9472 由 `telrio-local.nft` 限制在私网与 Tailnet。
- `ufi-bridge` 的本地套接字只在 `/run/ufi-bridge/`（`0700` 目录、`0600` 套接字）对 root 开放，不监听网络；`ufi-led`、`ufi-bark`、`ufi-web` 均以本机 Unix 套接字连接它。
- `ufi-web` 首次生成的自签证书 SAN 绑定当时的 `wlan0` IP；DHCP 地址变化后需重新签发（命令见 [`ufi-web/README.md`](ufi-web/README.md)）。

## 许可

本项目以 [Apache License 2.0](LICENSE) 发布，版权归 ufi003-telrio-stack contributors（2026）。`ufi-bridge` 与 `ufi-led` 所在的 Rust 工作区使用 Telrio v0.1.4 的 `telrio-proto` 与 Telrio v0.1.3 的 `telrio-amr-wb`（Apache-2.0），相关版权与第三方声明见 [`NOTICE`](NOTICE)、[`ufi-led/LICENSE`](ufi-led/LICENSE)、[`ufi-led/crates/telrio-amr-wb/NOTICE`](ufi-led/crates/telrio-amr-wb/NOTICE)。选择 Apache-2.0 是因为它与上游 Telrio 的许可证一致，包含明确的专利授权，并与补丁分发方式兼容。

## 上游与致谢

- Telrio：<https://github.com/xinvexo/telrio>（v0.1.4）
- KyonLi ufi003-debian：<https://github.com/KyonLi/ufi003-debian>（13.1-14）
- OpenStick：<https://github.com/OpenStick/OpenStick>（v1）
- bkerler/edl：<https://github.com/bkerler/edl>（3.62）
- Tailscale：<https://tailscale.com/>
- Android Platform-Tools：<https://developer.android.com/tools/releases/platform-tools>
