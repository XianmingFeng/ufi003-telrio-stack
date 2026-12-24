# Tailscale 自动恢复看门狗

每分钟检查一次 `tailscale status --json`。只有同时满足以下条件才重启 `tailscaled`：

- `wlan0` 存在 IPv4 默认路由（Wi-Fi 正常）；
- `BackendState=Running` 但 `Self.Online=false`，或本地状态查询超时/失败；
- 连续 3 次检查都是异常（约 3 分钟）；
- 距离上一次自动重启超过 10 分钟（冷却）。

`NeedsLogin`、`Stopped`、`Starting`、`NoState`、`NeedsMachineAuth` 属于重启无法解决的状态，只清零计数不重启；Wi-Fi 断开时同样只清零。重启前后日志写入 journal（`journalctl -u tailscale-watchdog`），计数与最近重启时间保存在 `/run/tailscale-watchdog/`，重启后自动清空。

`tailscaled.service` 的 `Restart=on-failure` 只处理进程崩溃，不处理“进程存活但控制面 long-poll 卡住”的情况；本看门狗补上这一层。重启 `tailscaled` 只会短暂中断 Tailscale 隧道，不影响 Telrio 的 Hub/Node、IMS 和蜂窝服务。

## 安装

设备端暂存目录 `/root/ts-watchdog-stage` 放 `tailscale-watchdog.sh`、两个 unit、`install.sh` 和 `SHA256SUMS`，然后执行 `sh /root/ts-watchdog-stage/install.sh`。安装脚本会校验 SHA-256 后安装到 `/usr/local/sbin/tailscale-watchdog`、`/etc/systemd/system/tailscale-watchdog.{service,timer}`，并启用 timer。

卸载：`systemctl disable --now tailscale-watchdog.timer`，再删除上述三个文件和 `/run/tailscale-watchdog`。

## 测试

脚本支持环境变量覆盖 `TAILSCALE_BIN`、`SYSTEMCTL_BIN`、`STATE_DIR`、`ROUTE_FILE`、`FAIL_THRESHOLD`、`COOLDOWN`，可在不触碰真实服务的情况下模拟各种状态（见 `test.sh`）。
