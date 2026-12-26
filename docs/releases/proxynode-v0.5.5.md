# Proxynode v0.5.5

针对不同硬件规格主机（尤其是 `1C / <1 GiB / 0 Swap` 低配小内存节点）补充硬件资源上报、内存自动收敛以及端口跳跃重载容错与退避机制。

## 更新内容

- **主机硬件规格上报**：
  - Linux 宿主机通过 `/proc/meminfo` 与 `runtime.NumCPU()` 上报 `cpu_cores`、`mem_total_bytes`、`mem_available_bytes`、`swap_total_bytes`、`swap_free_bytes` 与自动计算的 `worker_mem_limit_bytes` 至面板 `status.resources`。
- **低配主机内存收敛**：
  - 对总内存 `≤ 4 GiB` 的主机自动为代理 worker 注入合理的 `GOMEMLIMIT`（`≤ 1.5 GiB` 约 38% 并保留 192 MiB/60% 保护；`1.5–4 GiB` 约 50%；超过 `4 GiB` 不限制；若环境变量已显式设置 `GOMEMLIMIT` 则优先保留）。
  - worker 在写入 `ready.json` 前执行 `runtime.GC()` 与 `debug.FreeOSMemory()`，降低启动峰值对低内存宿主机的压力。
- **端口跳跃执行顺序与容错优化**：
  - 重载流程调整为**先停止旧 worker → 在内存与 CPU 空闲窗口应用端口跳跃防火墙规则 → 再启动新 worker**，任一步失败均对称回滚上一版规则与 worker。
  - 防火墙命令超时由 `10s` 放宽至 `30s`，并明确区分超时（`timed out after 30s`）与 `SIGKILL`。
  - 当 `nft` 执行失败且宿主机存在 `iptables` 时自动回退至 `iptables` / `ip6tables` 独立链，切换后端时自动清理旧表/旧链。
- **失败 revision 指数退避**：
  - 同一配置 revision 应用失败后按 `30s → 60s → 120s → 300s` 退避，避免在每 15 秒轮询中反复停起在线 worker；配置 revision 变更、手动重试/重启或 worker 异常退出时立即跳过退避重试。

## 升级说明

本版本无需面板数据库迁移，向后兼容旧版 ProxyBoard；建议配套部署最新 ProxyBoard `main` 以展示主机硬件规格并启用按内存分级的缓冲参数推荐。

独立安装执行：

```sh
sudo pnode update --version proxynode-v0.5.5
```

面板托管主机在更新时指定 `proxynode-v0.5.5`。安装包提供 Linux `amd64`、`arm64` 及 `SHA256SUMS`。
