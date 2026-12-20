# mosdns-x · Flock-YT 维护版

[![CI](https://github.com/Flock-YT/mosdns-x/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/Flock-YT/mosdns-x/actions/workflows/test.yml)
[![License](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)

**用一台 DNS 转发器管理多台设备的访问权限，查看每台设备的解析记录。** 管理员为每个客户端生成独立的加密 DNS 链接。设备丢失时，可以只停用这条链接，其他设备照常解析。

[Docker Hub](https://hub.docker.com/r/flockyt/mosdns-x) · [下载发行包](https://github.com/Flock-YT/mosdns-x/releases) · [部署与升级](docs/deployment.md) · [控制台配置](docs/console.md) · [更新日志](CHANGELOG.md) · [参与开发](CONTRIBUTING.md)

![运行概览，展示最近 24 小时查询趋势、峰值、客户端与域名排行](docs/images/overview.png)

<details>
<summary>查看更多截图 · 流量分析、域名排行、客户端管理</summary>

所有截图均来自离线预览，使用模拟请求和示例域名。

| 流量趋势、访问热力图与缓存 | 域名排行与请求占比 |
| --- | --- |
| [![流量分析](docs/images/analysis.png)](docs/images/analysis.png) | [![域名排行](docs/images/ranking.png)](docs/images/ranking.png) |

![客户端的查询次数、最近访问时间、启用状态与凭证管理](docs/images/clients.png)

</details>

## 与上游主分支的区别

本仓库由 Flock-YT 独立维护。下表以 [pmkol/mosdns-x 主分支](https://github.com/pmkol/mosdns-x/tree/main) 的共同基线 [v26.05.25 · 10d52d1](https://github.com/pmkol/mosdns-x/tree/10d52d14255b97f73ff90e5d68705f240b20d071) 为准。维护版使用独立的 `v1.0.0-rc.1` 等版本号，命令仍为 `mosdns`。

| 使用场景 | 上游基线 | Flock-YT 维护版 |
| --- | --- | --- |
| 常规 DNS 转发 | 插件流水线，支持 UDP、TCP、DoT、DoQ、DoH 和 DoH3 | 省略 `console` 时保留原监听方式 |
| 多设备接入 | 通过配置和插件设置规则 | 可选单管理员控制台，按专属链接识别、停用、重置或删除客户端 |
| 排查异常流量 | 日志、指标及查询统计插件 | 内置趋势、热力图、失败排行、按设备和域名联动查询、管理审计 |
| 数据保留 | 按日志和插件配置管理 | 可单独关闭查询明细，网页调整明细与汇总保留期，默认 7 天和 30 天 |
| 转发与缓存 | 并行转发与缓存插件 | 增加智能上游选择、分支负载调度、活跃缓存续期和 ECS 缓存 |
| 规则维护 | 既有配置与匹配机制 | 增加参数展开、请求标签、IP 信息标记、热门域名记录 |

> **迁移前请先选定访问模式。** 添加 `console` 后，整个实例只接收携带有效凭证的 DoH 和 DoH3 请求，本机和内网也一样。普通 DNS 监听不能与该模式混用。需要同时提供两类服务时，请使用独立实例，并将普通 DNS 限制在可信网络。

## 快速部署

### 下载二进制

从[本仓库 Releases](https://github.com/Flock-YT/mosdns-x/releases) 选择系统和架构，下载 ZIP 与同一版本的 `SHA256SUMS`。以下以 Linux x86-64 全新安装为例。

```sh
grep '  mosdns-linux-amd64.zip$' SHA256SUMS | sha256sum -c -
unzip mosdns-linux-amd64.zip -d mosdns-x
cd mosdns-x
./mosdns version
```

**仅试用普通 DNS** 时直接执行 `./mosdns start -c config.yaml`。包内默认配置只监听本机 `127.0.0.1:5533`，可在另一个终端运行 `dig @127.0.0.1 -p 5533 example.org` 验证。

**使用 Web 控制台** 时先准备域名、可信证书与私钥。复制示例，修改 `console.public_url`、证书路径、监听端口与上游。默认示例需要 `8443/TCP` 和 `8443/UDP`。

```sh
cp docs/console.yaml private.yaml
# 编辑 private.yaml，确认 fullchain.pem 和 privkey.pem 可读
./mosdns admin-password -c private.yaml
./mosdns start -c private.yaml
```

打开 [本机控制台](http://127.0.0.1:9090/)，登录后选择「添加客户端」。把完整链接填入支持自定义 DoH 路径的设备，访问一个新域名，确认设备显示「已接入」。链接只展示一次，持有者即可使用。

### Docker 镜像

[Docker Hub](https://hub.docker.com/r/flockyt/mosdns-x) 和 [GHCR](https://github.com/Flock-YT/mosdns-x/pkgs/container/mosdns-x) 提供相同的 Linux amd64、arm64 镜像。可直接下载候选版并检查版本。

```sh
docker pull flockyt/mosdns-x:v1.0.0-rc.1
docker run --rm flockyt/mosdns-x:v1.0.0-rc.1 version
```

也可使用 `ghcr.io/flock-yt/mosdns-x:v1.0.0-rc.1`。首个正式版发布后，`docker pull flockyt/mosdns-x` 会下载最高正式版。生产环境建议固定完整版本号，方便回滚。

### Linux Docker Compose

在源码根目录按[容器部署步骤](docs/deployment.md#docker)准备 `runtime/config.yaml`、证书、私钥和数据目录，然后执行以下命令。以下示例在当前终端指定镜像。长期部署可把同一设置写入 `.env`。

```sh
export MOSDNS_IMAGE=flockyt/mosdns-x:v1.0.0-rc.1
docker compose pull mosdns
docker compose run --rm --pull never mosdns admin-password -c config.yaml
docker compose up -d --no-build --pull never
```

管理员端口只绑定回环地址。远程管理请使用 [SSH 隧道](docs/deployment.md#remote) 或 [HTTPS 反向代理](docs/console.md#管理安全和反向代理)。请勿将带凭证的请求路径写入公开日志。

## 开发与发布

源码已包含打包后的前端。使用 [go.mod](https://github.com/Flock-YT/mosdns-x/blob/main/go.mod) 指定的 Go 工具链即可编译。

```sh
go build -o mosdns .
./mosdns version
```

- [贡献指南](CONTRIBUTING.md) 包含前端构建、模拟数据预览、截图和测试命令。
- [发布流程](docs/release.md) 说明版本标签、自动检查、跨平台包、容器镜像和失败恢复。
- [安全反馈](SECURITY.md) 说明如何脱敏和私下报告问题。
- [上游 Wiki](https://github.com/pmkol/mosdns-x/wiki) 可用于查阅通用插件和配置。维护版新增功能请以本仓库文档为准。

## 来源与许可

基于 [pmkol/mosdns-x](https://github.com/pmkol/mosdns-x) 和 [IrineSistiana/mosdns v4](https://github.com/IrineSistiana/mosdns/tree/v4)，感谢原作者与贡献者。项目沿用 [GNU GPL v3](LICENSE)。发行包附带前端第三方许可清单 `web-licenses.md`。
