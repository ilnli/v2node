# Proxynode v0.5.1

同步上游 `v2node` / `Xray-core` 稳定更新，并补齐 Hysteria2 防探测与防滥用加固及网关空 SNI 保护。

## 更新内容

- 选择性同步 `wyx2685/v2node v0.4.8` 更新（含 Shadowsocks 2022 128-bit 密钥长度修复、链接管理与出站处理改进）。
- 自有 `Xray-core` fork 升级至 `df747ca48787`（升级 `quic-go v0.65.1`，包含 Hysteria v2.14.0 UDP 转发优化 `#7487`、Hysteria panic 修复 `#7591`、Brutal 逻辑调整 `#7356`、UDP 会话管理改进，以及 `#7600`、`#7609`、`#7692` 修复）。
- Hysteria2 在 `ignore_client_bandwidth=true` 时显式强制使用 `bbr` 拥塞控制，避免客户端 `Hysteria-CC-RX` 在新版 Xray 下仍触发 Brutal。
- Hysteria2 默认返回轻量本地 HTML 404 伪装响应，替换 Go 默认 `http.NotFoundHandler()` 特征；支持通过 `network_settings.masquerade` 配置伪装（`404` / `string` / `file` / `proxy`），且 `proxy` 目标严格限制为 `localhost`、回环 IP 或 `unix` socket，拒绝外站域名与公网 IP，防止节点被滥用为免费 CDN/反代。
- Gateway 移除单证书模式下空 SNI 回退返回证书的分支，避免空 SNI 探测泄露证书信息。

## 升级说明

本版本无需面板数据库迁移；建议配套更新 ProxyBoard `main`（含 `masquerade` 私有字段隔离、`reject_unknown_sni` 与回环伪装服务端校验及 sing-box `mport` 格式修正）。

独立安装执行：

```sh
sudo pnode update --version proxynode-v0.5.1
```

面板托管主机在更新时指定 `proxynode-v0.5.1`。安装包提供 Linux `amd64`、`arm64` 及 `SHA256SUMS`；更新不会自动更改现有节点配置。

## 验证说明

发布流水线在 Linux 环境下执行 Go 全套测试、核心竞态检测、部署脚本测试、真实托管 worker 生命周期及官方 Mihomo 互通验证，通过后构建 Linux `amd64` / `arm64` 安装包与 `SHA256SUMS`，全部附件校验上传完成后公开 Release。
