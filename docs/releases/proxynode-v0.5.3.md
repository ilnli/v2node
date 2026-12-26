# Proxynode v0.5.3

新增由面板显式下发参数的远程网络调优命令 `optimize_network`，代理端不再硬编码任何默认目标值，严格按 `command.params` 执行白名单校验、应用与持久化。

## 更新内容

- 托管命令 `Command` 新增可选字段 `params`，支持 `action: "optimize_network"` 接收以下 10 项白名单 sysctl 参数（至少传一项，拒绝空对象、未知键、`null` 值及越界取值）：
  - `default_qdisc`（`fq` / `fq_codel` / `fq_pie` / `cake` / `pfifo_fast`）
  - `tcp_congestion_control`（`bbr` / `bbr2` / `bbr3` / `cubic` / `reno`）
  - `rmem_max`、`wmem_max`（`212992`–`268435456` 字节）
  - `tcp_rmem`、`tcp_wmem`（`[min, default, max]`，`4096 <= min <= default <= max <= 536870912`）
  - `somaxconn`（`128`–`65535`）
  - `tcp_fastopen`（`0`–`3`）
  - `tcp_mtu_probing`（`0`–`2`）
  - `ip_local_port_range`（`[low, high]`，`1024 <= low < high <= 65535` 且 `high - low >= 1000`）
- 写入 `/proc/sys` 与生成持久化配置时，始终保证 `net.core.default_qdisc` 位于 `net.ipv4.tcp_congestion_control` 之前。
- 仅在显式请求 `tcp_congestion_control: "bbr"` 且当前内核未启用/未列出 `bbr`、同时 `bbr_module_available` 为 `true` 时，调用 `modprobe tcp_bbr`（10 秒超时、无 shell）并写入 `/etc/modules-load.d/proxynode-bbr.conf`；若模块不可用或加载失败，则跳过拥塞控制修改并继续应用其余合法参数。
- 仅当 `/proc/sys` 实际值变化时才执行写入；已匹配的请求参数仍会按规范顺序原子写入 `/etc/sysctl.d/99-proxynode-network.conf`（内容无变化时跳过重写）。
- 仅当 `rmem_max` 或 `wmem_max` 实际发生变化时重启托管 worker 以重新绑定 UDP 缓冲区，其余参数变更不中断现有连接；命令执行完成后在同一份心跳报告中立即刷新 `network` 状态。
- 非 Linux 平台调用 `optimize_network` 返回明确的不支持错误。

## 升级说明

本版本无需面板数据库迁移，也不会在升级时自动修改主机内核参数。请配套部署最新 ProxyBoard `main`，以使用带参数校验与可编辑表单的 `optimize_network` 下发功能（含 MCP `admin_hosts_action` 的 `params` Schema）。

独立安装执行：

```sh
sudo pnode update --version proxynode-v0.5.3
```

面板托管主机在更新时指定 `proxynode-v0.5.3`。安装包提供 Linux `amd64`、`arm64` 及 `SHA256SUMS`。

## 验证说明

发布流水线在 Linux 环境下执行 Go 全套测试、核心竞态检测、部署脚本测试、真实托管 worker 生命周期及官方 Mihomo 互通验证，通过后构建 Linux `amd64` / `arm64` 安装包与 `SHA256SUMS`，全部附件校验上传完成后公开 Release。
