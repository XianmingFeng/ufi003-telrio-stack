# ufi-bark · Telrio 短信 Bark 推送

独立的小型 Go 服务：优先订阅 `ufi-bridge` 的短信事件即时推送，同时保留对 Telrio Node 落盘的短信历史 `sms.jsonl` 的定时扫描作为补漏，把新收到的短信通过 [Bark](https://github.com/Finb/Bark) 推送到 iPhone / Apple Watch。它和 `ufi-led`（只管灯）、`ufi-web`（管理面板）解耦，不占用 Telrio Hub 客户端登录位，也不依赖 Tailscale 在线；只要棒子能连上外网并访问 Bark 服务器，就能在 Telrio App 连不上时收到短信内容。

## 工作方式

1. 订阅本地 `ufi-bridge` 的 Unix 套接字（默认 `/run/ufi-bridge/hub.sock`）的 `sms` 主题，收到 `sms_appended` 事件后立即处理其中 `direction == "in"` 的记录；桥接器断开时自动重连。
2. 同时按 `poll_ms` 扫描 `/srv/node-data/telrio/node/sms.jsonl`（Telrio Node 在收到/发出短信时追加的一行一个 JSON 记录），用于补上桥接器重启、尚未启动或事件遗漏期间的短信。
3. 两条路径共用同一份持久化 `seen` 去重表（优先按 `remote_id`），同一条短信不会因“桥接事件先到、文件扫描后到”而重复推送；首次启动或状态文件缺失时会把已有文件记录记为基线，不推送旧短信。
4. 把短信正文作为 Bark `body`，标题默认为 `新短信 · <发送号码>`（可通过 `include_sender` 关闭），POST JSON 到 Bark 服务器的 `/push` 端点：
   - 默认服务器 `https://api.day.app`；
   - 也支持自建 bark-server（`server` 填到服务根地址或 `/push` 均可）；
   - 支持 `device_key` 单设备或 `device_keys` 多设备数组。
5. 推送失败会保留在 `state.json` 的待发队列里，按 2/4/8/16/32/60 秒退避重试；网络恢复后补发。待发队列上限默认 100 条。
6. 节点压缩/重写 `sms.jsonl` 时会检测 inode 与文件大小变化，从头重读但依靠持久化的 `seen` 列表避免重复推送。
7. 日志只写记录的计数与状态，不写短信正文、号码和 Bark Key。

## 配置

配置文件默认 `/etc/ufi-bark/config.json`（权限 0600）。模板见 [`deploy/config.example.json`](deploy/config.example.json)。

| 字段 | 默认值 | 说明 |
|---|---|---|
| `server` | `https://api.day.app` | Bark 服务器根地址；自建时改成自己的 `https://bark.example.com` |
| `device_key` | 空 | Bark App 里复制的设备 Key（单设备） |
| `device_keys` | `[]` | 多设备 Key 数组；非空时优先于 `device_key` |
| `group` | `短信` | Bark 通知分组 |
| `sound` | 空 | 自定义铃声名称；留空使用 App 默认铃声 |
| `level` | `timeSensitive` | `active` / `timeSensitive` / `passive` / `critical` 或留空 |
| `title` | `新短信` | 通知标题主体 |
| `include_sender` | `true` | 标题追加 ` · <peer_number>` |
| `include_line` | `false` | 是否把线路标签/号码放到副标题 |
| `sms_file` | `/srv/node-data/telrio/node/sms.jsonl` | Telrio Node 短信历史路径 |
| `state_file` | `/var/lib/ufi-bark/state.json` | 去重与待发队列持久化路径 |
| `bridge_socket` | `/run/ufi-bridge/hub.sock` | `ufi-bridge` 本地套接字；设为空字符串可关闭事件订阅，仅使用文件扫描 |
| `device_id` | 主机名 | 单 Hub 多节点时只处理桥接事件中 `device_id` 匹配的记录（文件扫描路径始终只读本机 `sms.jsonl`）；留空回落到主机名 |
| `poll_ms` | `1000` | 短信文件扫描间隔（毫秒，最小 100）；桥接事件到达时立即触发处理 |
| `timeout_sec` | `10` | Bark HTTP 超时 |
| `retry_max_sec` | `60` | 失败重试最大退避间隔 |
| `max_pending` | `100` | 待发队列上限（超出丢弃最旧的） |
| `max_seen` | `2000` | 记住的最近 `remote_id` 数量 |

`device_key` 为空时服务不会读取短信日志，只在 journal 里提示等待配置；填入 Key 后重启服务（或服务在等待循环中自动重新读取配置）即可开始工作。

## 构建与测试

使用 Go 1.27.5（`go.mod` 声明 `go 1.25`），无第三方依赖：

```sh
cd app
go vet ./...
go test ./...
go test -race ./...
sh build.sh      # 生成 ../ufi-bark 和 ../BARK.SHA（linux/arm64）
```

## 部署

设备端新建 `/root/ufi-bark-stage`，放入：

- `ufi-bark`（ARM64 二进制）、`BARK.SHA`
- `ufi-bark.service`、`config.example.json`、`install`

```sh
# 在设备上执行；TARGET_HOST 按实际主机名设置
TARGET_HOST=<主机名> sh /root/ufi-bark-stage/install.sh
```

安装脚本会安装到 `/usr/local/lib/ufi-bark/ufi-bark`、`/etc/systemd/system/ufi-bark.service`，创建 `/etc/ufi-bark/config.json`（若不存在，从示例复制，`device_key` 为空）并启用 `ufi-bark.service`。随后在 `/etc/ufi-bark/config.json` 填入 Bark Key，执行：

```sh
systemctl restart ufi-bark
/usr/local/lib/ufi-bark/ufi-bark -config /etc/ufi-bark/config.json -test
journalctl -u ufi-bark -n 20 --no-pager
```

看到 `test push sent` 且 iPhone 收到测试通知即配置成功。新短信到达后，Bark 通知标题为 `新短信 · <发送号码>`，正文为短信原文。

状态文件位于 `/var/lib/ufi-bark/state.json` 和 `/run` 之外；systemd unit 使用 `StateDirectory=ufi-bark`、`ProtectSystem=strict`、`MemoryMax=32M`，只允许访问网络、读取短信历史、连接 `/run/ufi-bridge/hub.sock` 并写自己的状态目录。

## 许可

Apache License 2.0（见上级目录 `LICENSE`）。
