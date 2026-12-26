# Proxynode v0.5.2

新增主机内核与网络调优参数的只读上报，便于在面板集中排查每台托管主机是否已启用内核 BBR、合适队列算法及足够的 UDP/TCP 缓冲区。

## 更新内容

- 托管代理心跳（`/api/v2/agent/report`）新增可选只读字段 `network`，采集并上报：
  - 内核版本 `kernel` 与 TCP 拥塞控制 `tcp_congestion_control`、`tcp_available_congestion_control`
  - `tcp_bbr` 内核模块可用性检测 `bbr_module_available`（检查 `/lib/modules` 与 `/usr/lib/modules` 下的 `tcp_bbr.ko*`）
  - 默认队列算法 `default_qdisc`
  - Socket/TCP 缓冲区上限 `rmem_max`、`wmem_max`、`tcp_rmem`、`tcp_wmem`
  - 连接与端口参数 `somaxconn`、`tcp_fastopen`、`tcp_mtu_probing`、`ip_local_port_range`
  - 进程文件描述符上限 `nofile_soft`、`nofile_hard`（基于 `RLIMIT_NOFILE`，并对 `RLIM_INFINITY` 做安全钳制）
- 非 Linux 平台不发送 `network` 字段；个别 `/proc/sys` 项缺失或不可读时自动跳过，不影响节点运行与管理心跳。

## 升级说明

本版本无需面板数据库迁移，也不会自动修改任何主机内核参数或节点配置；建议配套部署最新 ProxyBoard `main`，以启用后端校验评估与主机管理页的「网络与内核参数」展示及定制化 `sysctl` 优化命令。

独立安装执行：

```sh
sudo pnode update --version proxynode-v0.5.2
```

面板托管主机在更新时指定 `proxynode-v0.5.2`。安装包提供 Linux `amd64`、`arm64` 及 `SHA256SUMS`。

## 验证说明

发布流水线在 Linux 环境下执行 Go 全套测试、核心竞态检测、部署脚本测试、真实托管 worker 生命周期及官方 Mihomo 互通验证，通过后构建 Linux `amd64` / `arm64` 安装包与 `SHA256SUMS`，全部附件校验上传完成后公开 Release。
