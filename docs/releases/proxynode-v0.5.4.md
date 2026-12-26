# Proxynode v0.5.4

新增托管 Hysteria2 自动 UDP 端口跳跃（Port Hopping）支持，节点配置端口段后由代理端自动维护内核 UDP 端口转发规则，缓解晚高峰单端口 UDP QoS / 限速与间歇性断流。

## 更新内容

- 托管清单 `Node` 新增可选字段 `port_hopping`（`[{from, to}]`）：
  - 仅允许 `hysteria2` 节点使用，单节点最多 `16` 段，端口范围须在 `1024–65535` 之间。
  - 启动前采用区间重叠校验，禁止与本机任何其他 UDP 监听端口或跳端口段重叠。
- Linux 宿主机自动维护内核 UDP 重定向规则：
  - 优先使用 `nftables` 独立表 `inet proxynode_porthop`（同时支持 IPv4 与 IPv6 监听地址匹配）原子刷新。
  - 当宿主机无 `nft` 时自动回退至 `iptables` / `ip6tables` 独立链 `PROXYNODE_PORTHOP`。
  - 未配置跳端口且本进程未安装过规则时为纯空操作（不会调用防火墙命令）。
  - 规则应用失败时自动回滚 worker 与上一版转发规则；身份吊销或进程退出时自动清理转发规则。
- 非 Linux 平台在配置 `port_hopping` 时返回明确的不支持错误。

## 升级说明

本版本无需面板数据库迁移，也不会在升级时自动添加任何防火墙规则；建议配套部署最新 ProxyBoard `main`（同步包含 Hysteria2 端口跳跃配置/冲突检测、`hop_interval` 订阅导出，以及主机/证书/低频国内连通性巡检与邮件/Telegram 告警）。

独立安装执行：

```sh
sudo pnode update --version proxynode-v0.5.4
```

面板托管主机在更新时指定 `proxynode-v0.5.4`。安装包提供 Linux `amd64`、`arm64` 及 `SHA256SUMS`。

## 验证说明

发布流水线在 Linux 环境下执行 Go 全套测试、核心竞态检测、部署脚本测试、真实托管 worker 生命周期及官方 Mihomo 互通验证，通过后构建 Linux `amd64` / `arm64` 安装包与 `SHA256SUMS`，全部附件校验上传完成后公开 Release。
