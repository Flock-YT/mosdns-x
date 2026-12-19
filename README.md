# Mosdns-x

Mosdns-x 是可通过插件定制查询处理流程的 DNS 转发器。

[Web 控制台与客户端白名单](docs/console.md) · [严格模式配置示例](docs/console.yaml)

启用控制台后，管理员可以签发和撤销客户端专属链接，查看请求趋势、域名排行和查询日志。此模式只接收带凭证的 DoH 和 DoH3 查询。未添加 `console` 的配置保留原有行为。

[配置与教程](https://github.com/pmkol/mosdns-x/wiki) · [监听与上游协议测试](pkg/server/transport_test.go) · [下载与更新日志](https://github.com/pmkol/mosdns-x/releases) · [Telegram 社区](https://t.me/mosdns)

Linux 辅助脚本 [easymosdns](https://github.com/pmkol/easymosdns) · 上游项目 [mosdns-v4](https://github.com/IrineSistiana/mosdns/tree/v4)
