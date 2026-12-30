# UFI003 管理台（ufi-web）

单文件 Go 服务，在 Debian ARM64 上运行。无第三方 Go 依赖；构建环境 Go 1.27.5（`go.mod` 声明 `go 1.25`）。静态资源随可执行文件嵌入。

应用说明与设计文档见上级仓库的 [README](../README.md)。

## 构建与测试

在 `app/` 目录执行：

```sh
go vet ./...
go test ./...
go test -race ./...
sh build.sh
```

`build.sh` 会 `gofmt -w main.go`，然后用 `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../ufi-web .` 生成二进制，并写入 `../WEB.SHA`。

## 运行方式

- HTTP：`127.0.0.1:8180`；
- HTTPS：`0.0.0.0:8443`，证书 `/etc/ufi-web/panel.crt`、`/etc/ufi-web/panel.key`；
- 凭证：首次启动读取 `/etc/ufi-web/admin` 并生成 PBKDF2-SHA256 哈希 `/var/lib/ufi-web/admin.hash`；支持 52 字节新格式（4 字节迭代数 + 16 字节盐 + 32 字节哈希）和 48 字节旧格式（600,000 次迭代，首次登录后自动升级）；
- 会话：`/var/lib/ufi-web/sessions.json`（30 天，0600，原子写入）；改密或退出会清理会话；
- Tailscale Serve 信任：`/etc/ufi-web/serve-name` 写入完整 MagicDNS 域名（不带结尾点），Serve 以 `127.0.0.1` 反代到 8180 时通过 Host 校验；
- Tailscale 登录主机名：可选配置 `/etc/ufi-web/tailnet-hostname`，写入期望的 Tailnet 主机名；未配置时 `tailscale up` 不传 `--hostname`；
- 可选环境变量：`TARGET_HOST` 指定安装脚本期望的主机名（示例默认 `example-node`）；`PANEL_USB_IP`、`PANEL_FAILSAFE_IP` 在首次签发证书时追加 USB 网卡/应急热点的 SAN 地址；
- 状态来源：`/run/ufi-led/live.json`、`/run/ufi-led/status`、`/etc/ufi-web/cell-pref`（蜂窝关闭时保存的接入偏好，重新开启后恢复 VoLTE/VoWiFi）、`/run/ufi-bridge/hub.sock`（线路控制命令、eSIM 状态与命令）、`/etc/ufi-bark/config.json` 与 `/var/lib/ufi-bark/state.json`（状态卡片与设置页读写 Bark 配置/待发队列，不返回 Key）、NetworkManager keyfile、systemd（含 `ufi-bridge`、`ufi-bark` 服务状态与重启）、`nft list table inet ufi_guard`，以及只读 AT 口 `/dev/wwan0at1`（不占用 Telrio 的 `wwan0at0`/`wwan0qmi0`）。
- 蜂窝线路：`cell` 动作在蜂窝关闭时只保存接入偏好到 `/etc/ufi-web/cell-pref`，重新开启蜂窝后先 `SetFlightMode(false)` 再按保存的偏好发送 `SetLineMode`（Telrio Node 自身在关闭无线电时会清除 VoLTE 偏好）；关闭蜂窝前也会记录当前接入偏好。
- eSIM 页：`GET /api/esim` 从 `ufi-bridge` 快照读取本机设备的 `card_slot`（`euicc` 时含 `eid`、`active_iccid`、`profiles`）与 `esim_install` 进度并归一化输出（同时并入 `/api/status` 的 `esim` 字段）；`POST /api/esim` 支持 `preview`（`smdp` + `activation_code` 或完整 `LPA:1$…`）、`install`（`activation_code`、`expected_eid`、`expected_iccid`、可选 `confirmation_code`）、`switch`、`rename`、`delete`，通过桥接器 `name=esim` 命令转发到 Hub，最长等待 340 秒（HTTP 写超时同步放宽）；非 eUICC 卡槽仅显示卡槽状态；
- 设置页：`GET/POST /api/settings` 分 `bark`、`bridge`、`web`、`system` 四类保存：Bark 配置写 `/etc/ufi-bark/config.json`（0600，重启 `ufi-bark`）；`bark.key_items` 只返回每项 Key 的 `id`（哈希前缀）与 `masked`（首 4 位 + 8 个圆点 + 末 4 位），POST 用 `add_keys` 追加、`remove_keys` 按 id 逐项删除、`clear_keys` 清空全部，绝不返回完整 Key；事件桥写 `/etc/ufi-bridge/config.json` 的 `client_name` / `reconnect_secs`（重启 `ufi-bridge`）；管理台写 `/etc/ufi-web/serve-name` 与 `tailnet-hostname`（Serve 域名即时生效）；系统时间通过 `timedatectl` 设置时区与 NTP（时区列表来自 `timedatectl list-timezones`）。指示灯夜间模式复用现有 `led` 操作。

状态接口使用后台刷新的 stale-while-revalidate 缓存（服务 10 秒、Wi-Fi 20 秒、信号 60 秒）；缓存过期时 `/api/status` 立即返回旧值并带 `stale:true`，页面约 0.5 秒后补拉。静态资源在启动时预压缩 gzip 并计算 ETag；`index.html` 引用带内容版本号的 `/ui.js?v=…` 与 `/ui.css?v=…`，匹配版本号的请求返回 `immutable` 长缓存；其余 API 响应 `Cache-Control: no-store`。manifest 只引用 180 与 192 像素图标。

## 安全边界

- `ufi-web` 只接受来自回环、私网与 `100.64.0.0/10`（Tailnet）的连接；API 请求必须带 `X-UFI: 1` 头；写操作校验 `Origin`；
- 响应头包含 CSP、`X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`；
- 管理登录按 IP 计数，6 次失败后节流；PBKDF2 在全局锁外执行并由单令牌信号量串行化；
- Bark 状态与设置接口只返回是否已配置、设备数量、脱敏后的 Key 条目（`id` + `masked`）、待发队列、服务器与分组，绝不返回 `device_key` / `device_keys`；设置写入包含 URL、枚举、数值范围、主机名/域名与时区校验；
- eSIM 接口请求体上限 8 KB，激活码 / 确认码 / 备注由 `ufi-bridge` 按 `telrio-proto` 规则校验后经本机 Unix 套接字转发，不接触 Hub 令牌；
- `ufi-web.service` 的 `ReadWritePaths` 仅额外开放 `/etc/ufi-web`、`/etc/ufi-bark` 与可选的 `/etc/ufi-bridge`（由 `ufi-bridge` 安装脚本创建 0700 目录）；
- 局域网 8443 使用自签证书，证书指纹在部署输出中打印，核对后再登录；不要把 8180/8443 转发到公网。

## 部署文件

`deploy/` 包含：

- `ufi-guard.nft`：`ufi_guard` 表，阻断 `wwan*`/`rmnet*` 普通出站与转发，并限制 8180/8443 来源；
- `ufi-guard.service`：开机早期加载 `ufi-guard.nft`；
- `ufi-web.service`：带内存/任务数限制和最小文件系统写权限的 systemd unit；
- `install`：设备端安装脚本（要求主机名匹配 `TARGET_HOST`，未设置时示例值为 `example-node`；`/root/ufi-web-stage` 内有 `ufi-web` 与 `WEB.SHA`、`ufi-guard` 已运行）。脚本在缺少凭据时生成随机初始密码到 `/etc/ufi-web/admin`，并按当前 `wlan0` 地址与本机 hostname 生成自签 ECDSA P-256 证书；可选 `PANEL_USB_IP`、`PANEL_FAILSAFE_IP` 追加额外 SAN。

### 重新签发自签证书

当 `wlan0` 的 DHCP 地址变化导致局域网 HTTPS SAN 不匹配时，在设备上执行：

```sh
host=$(hostname)
ip=$(ip -o -4 addr show dev wlan0 | awk '{print $4}' | cut -d/ -f1 | head -1)
san="IP:$ip,DNS:$host,DNS:$host.local"
[ -n "${PANEL_USB_IP:-}" ] && san="$san,IP:$PANEL_USB_IP"
[ -n "${PANEL_FAILSAFE_IP:-}" ] && san="$san,IP:$PANEL_FAILSAFE_IP"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 \
  -subj "/CN=$host" -addext "subjectAltName=$san" \
  -keyout /etc/ufi-web/panel.key -out /etc/ufi-web/panel.crt
chmod 600 /etc/ufi-web/panel.key
systemctl restart ufi-web
```

### Tailscale Serve

```sh
printf '%s\n' <你的 MagicDNS 全名> > /etc/ufi-web/serve-name
systemctl restart ufi-web
tailscale serve --bg --https=443 http://127.0.0.1:8180
tailscale serve status
```

本仓库不包含密码、令牌、设备私钥或 SIM 标识。

## 开源协议

Apache License 2.0（见上级目录 `LICENSE`）。
