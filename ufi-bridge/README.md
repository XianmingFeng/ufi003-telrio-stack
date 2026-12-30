# ufi-bridge · Telrio Hub 本地事件与命令桥

`ufi-bridge` 是 UFI003 上唯一占用 Telrio Hub CLI 登录位的 Rust 服务。它把 Hub 的事件推到本机 Unix 套接字，并把本机组件发来的线路控制与 eSIM 命令转成 `ClientToHub` 请求；这样 `ufi-led`、`ufi-bark`、`ufi-web` 等组件可以同时接入，而不必各自实现 `telrio-proto` 或争抢单个 CLI 客户端槽位。

## 工作方式

- 读取 `/etc/telrio/hub.env` 的 `TELRIO_CLIENT_TOKEN`，通过 `telrio-proto` 以 `ClientPlatform::Cli`、`manual=false` 连接 `127.0.0.1:9472`；
- 默认 `client_id` 为 `<target>-local-led-v1`（`<target>` 默认取主机名，可用 `UFI_NODE_ID` 覆盖），沿用原有本地 CLI 槽位身份，重启或替换时不会被 Hub 当作新设备拒绝；
- 收到 `auth_ok` 后保存设备、Hub 状态快照；`device_updated` / `hub_updated` 更新快照并转发；`sms_appended`、短信删除、已读、来电、通话记录等按主题转发；
- 每个订阅者在连接时先收到当前快照（含 `connected` / `replaced` 标志），之后收到经过主题过滤的实时事件；桥接器与 Hub 断开时广播 `status`，订阅者据此把状态标为离线；
- 订阅者发送的 `cell` 命令被映射为 `SetFlightMode` / `SetLineMode`，`esim` 命令被映射为 `ClientToHub::Esim`，由桥接器分配 `req_id`、等待 Hub 的 `CmdAck` 并把结果（`message` 与可选 `preview`）回给请求方；`cell` 在通话状态时拒绝命令，eSIM 命令的通话占用由 Node 返回 `call_active`；
- 收到 `session_replaced` 时停止自动重连并在快照/状态里标记 `replaced=true`，与原先 `ufi-led` 的行为一致。

实时事件只做转发，不保存历史；短信的持久记录仍由 Telrio Node 的 `/srv/node-data/telrio/node/sms.jsonl` 提供，`ufi-bark` 在订阅桥接事件的同时保留文件扫描作为补漏和降级。

## 本地协议

套接字默认 `/run/ufi-bridge/hub.sock`（权限 0600，仅本机 root 可访问，服务启动时创建）。协议为每行一个 JSON 对象（NDJSON）。

### 请求（客户端 → 桥接器）

订阅事件并接收当前快照：

```json
{"v":1,"op":"subscribe","topics":["state","sms_notice","call_notice"]}
```

`topics` 省略或为空数组表示订阅全部主题。可用主题：

| 主题 | 内容 |
|---|---|
| `state` | `auth_ok` 快照、`device_updated`、`hub_updated` 原始事件 |
| `sms` | `sms_appended`、`sms_deleted`、`reads_updated` 原始事件（含正文与号码） |
| `sms_notice` | 由 `sms_appended` 去掉正文与号码后的最小通知（`device_id`、`direction`、`timestamp_sec`） |
| `calls` | `incoming_call_ringing`、通话历史事件原始内容 |
| `call_notice` | 由 `incoming_call_ringing` 去掉号码后的最小通知（`device_id`、`direction`、`phase`） |

查询当前状态快照：

```json
{"v":1,"op":"status"}
```

发送线路控制命令（等价于原 `ufi-led` 的 `on` / `off` / `volte` / `vowifi`）：

```json
{"v":1,"op":"command","id":1,"name":"cell","action":"volte"}
```

`action` 取值：

- `on` / `off`：发送 `SetFlightMode`（`on` 关闭飞行模式，`off` 打开）；
- `volte` / `vowifi`：发送 `SetLineMode`，目标 ICCID 取自当前快照中的 `card_slot.iccid` / `active_iccid` / `home_iccid`。

发送 eSIM 操作（需 Hub/Node v0.1.4，超时 320 秒）：

```json
{"v":1,"op":"command","id":2,"name":"esim","action":"preview","activation_code":"LPA:1$smdp.example.com$MATCH-1"}
```

`action` 取值与附加字段：

- `preview`：`activation_code`（完整 `LPA:1$…`，或由调用方拼好的激活码）；成功结果带 `preview`：
  `{"provider":"…","profile_name":"…","iccid":"…","confirmation_code_required":false}`；
- `install`：`activation_code`、`expected_eid`、`expected_iccid`，可选 `confirmation_code`（最长 128 字节）；
- `switch` / `delete`：`iccid`；
- `rename`：`iccid`、`nickname`（最多 64 字节 UTF-8，空字符串清除卡内备注）。

成功响应的 `message` 为 `preview_ready`、`profile_installed`、`profile_renamed`、`profile_switched` 或 `profile_deleted`；失败时 `error` 为 Node 返回的错误码（如 `not_euicc`、`call_active`、`sim_not_ready`、`esim_already_installed`、`esim_iccid_mismatch`、`confirmation_code_required`、`esim_wrong_confirmation_code`、`device_offline`）或桥接器本地校验错误 `invalid_activation_code` / `invalid_confirmation_code` / `esim_nickname_too_long` / `invalid_iccid` / `invalid_eid` / `invalid_action`。

### 响应（桥接器 → 客户端）

- `snapshot`（订阅时、Hub 重连后、以及向全部订阅者广播）：

```json
{"v":1,"type":"snapshot","connected":true,"replaced":false,"state":{"store_epoch":"…","hub":{…},"devices":[…]}}
```

- `status`（与 Hub 会话结束或 CLI 槽位被接管）：

```json
{"v":1,"type":"status","connected":false,"replaced":false}
```

- `event`（按订阅主题过滤）：

```json
{"v":1,"type":"event","topic":"sms","seq":1,"data":{…原始 Hub 帧或最小通知…}}
```

- `result`（命令响应，`id` 原样回传）：

```json
{"v":1,"type":"result","id":1,"ok":false,"error":"no_hub_session"}
```

成功结果在 `message` 非空时携带 `message`，eSIM 预览还会携带 `preview`：

```json
{"v":1,"type":"result","id":2,"ok":true,"message":"preview_ready","preview":{"provider":"Carrier","profile_name":"Travel","iccid":"8986000000000000001","confirmation_code_required":false}}
```

常见 `error`：`no_hub_session`、`hub_disconnected`、`busy`、`no_card`、`invalid_action`、`unknown_command`、`timeout`、`not_euicc`、`call_active`、`invalid_activation_code`、`invalid_confirmation_code`、`esim_nickname_too_long`。

## 配置文件与环境变量

可选读取 `/etc/ufi-bridge/config.json`（可用环境变量 `UFI_BRIDGE_CONFIG` 指定其他路径，示例见 [`deploy/config.example.json`](deploy/config.example.json)），支持字段 `hub_addr`、`hub_env`、`socket`、`target`、`client_id`、`client_name`、`reconnect_secs`。优先级为环境变量 > 配置文件 > 默认值；文件缺失或解析失败时使用默认值。`ufi-web` 的“设置”页只修改 `client_name` 与 `reconnect_secs`，保存后由 systemd 重启桥接器。

单 Hub 多节点部署时（Hub 装在另一根棒子或常开的 Tailnet 主机上），把 `hub_addr` 指向 Hub 的 Tailscale 地址（如 `100.x.y.z:9472`），`hub_env` 指向含同一 `TELRIO_CLIENT_TOKEN` 的文件；主机名与节点 ID 保持一致（如 `ufi004`），`client_id` 会派生为 `ufi004-local-led-v1`。`deploy/ufi-bridge.service` 的 `IPAddressAllow` 已放行 `localhost` 与 `100.64.0.0/10`（Tailscale），并需要 Hub 端打上 `patches/telrio-hub-multi-cli.patch` 以允许多个 Cli 客户端同时在线。

| 变量 | 默认值 | 说明 |
|---|---|---|
| `UFI_HUB_ADDR` | `127.0.0.1:9472` | Telrio Hub 地址 |
| `UFI_HUB_ENV` | `/etc/telrio/hub.env` | 读取 `TELRIO_CLIENT_TOKEN` 的文件 |
| `UFI_BRIDGE_SOCKET` | `/run/ufi-bridge/hub.sock` | 本地 Unix 流套接字 |
| `UFI_NODE_ID` | 主机名 | 目标 Telrio 节点 ID |
| `UFI_BRIDGE_CLIENT_ID` | `<target>-local-led-v1` | Hub 客户端 ID（保持原 CLI 槽位身份） |
| `UFI_BRIDGE_CLIENT_NAME` | `UFI003 Bridge` | Hub 客户端显示名 |
| `UFI_BRIDGE_RECONNECT_SECS` | `3` | 断开后的重连间隔 |

## 构建与测试

需要 Rust 1.100.1（或兼容版本）与 `aarch64-unknown-linux-musl` 目标；依赖 `telrio-proto`（来自 `ufi-led/crates/telrio-proto`，Telrio v0.1.4，Apache-2.0）。

```sh
cargo test --locked --offline
cargo run --example verify_tail -- /path/to/hub.env   # 仅验证 Hub 握手，不占用客户端槽位
sh build.sh                                           # 生成 ./ufi-bridge 与 ./BRIDGE.SHA
```

等价的手动交叉编译命令：

```sh
CARGO_TARGET_AARCH64_UNKNOWN_LINUX_MUSL_LINKER=rust-lld \
  cargo build --release --locked --target aarch64-unknown-linux-musl
```

产物：`target/aarch64-unknown-linux-musl/release/ufi-bridge`。`./ufi-bridge --test` 在内存中检查配置推导、事件脱敏与快照逻辑，不连接 Hub。

## 部署

把 `ufi-bridge`、`BRIDGE.SHA`、`deploy/ufi-bridge.service`、`deploy/install`（远程 Hub 另加 `deploy/config.example.json`）放到设备 `/root/ufi-bridge-stage`：

```sh
TARGET_HOST=<主机名> sh /root/ufi-bridge-stage/install
```

脚本创建 `/etc/ufi-bridge`（0700），安装到 `/usr/local/lib/ufi-bridge/ufi-bridge`、`/etc/systemd/system/ufi-bridge.service`，启用并重启服务，检查 `/run/ufi-bridge/hub.sock` 已创建。

从旧版 `ufi-led` 直连 Hub 升级时，先停止旧 `ufi-led` 再启动 `ufi-bridge`，然后安装订阅桥接器的新版 `ufi-led`；否则两个使用同一 `client_id` 的客户端会互相替换会话。

`ufi-bridge.service` 使用 `RuntimeDirectory=ufi-bridge`、`ProtectSystem=strict`、`ReadWritePaths=/run/ufi-bridge`、`RestrictAddressFamilies=AF_INET AF_UNIX`、`IPAddressAllow=localhost`、`MemoryMax=32M`、`TasksMax=16`。

## 安全说明

- 套接字位于 `0700` 目录下、权限 `0600`，只允许本机 root 访问；不要把该套接字暴露到网络；
- 日志只记录连接状态与错误计数，不记录短信正文、号码、Bark Key 或客户端令牌；
- 订阅者按需选择主题即可避免接触不需要的内容：`ufi-led` 只订阅 `state`、`sms_notice`、`call_notice`，`ufi-bark` 只订阅 `sms`。

## 许可

Apache License 2.0（见上级目录 `LICENSE`）。`telrio-proto` 来自 Telrio v0.1.4，版权与第三方声明见上级目录 `NOTICE` 与 `ufi-led/LICENSE`。
