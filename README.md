# mosdns-x · Flock-YT 维护版

> [!WARNING]
> **⚠️ v2026.12.31.2 破坏性更新**　升级前请停机备份，为每个实例准备独立可写的 `state_dir`。Compose 用户需新增 `/config/runtime-data` 可写挂载。三个插件迁移后不再更新旧 JSON。请先阅读[升级与回滚步骤](CHANGELOG.md#v202612312)。

[![CI](https://github.com/Flock-YT/mosdns-x/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/Flock-YT/mosdns-x/actions/workflows/test.yml)
[![License](https://img.shields.io/badge/license-GPL--3.0-blue)](LICENSE)

**在同一个面板按服务查看 DNS 查询量、排行榜和日志。** 服务和监听仍由配置文件定义。使用 DoH 时，管理员可以为每位用户生成一条加密 DNS 专属链接。同一人的手机和电脑共用链接，查询量合并统计。停用某位用户时，其他用户仍可正常解析。

[Docker Hub](https://hub.docker.com/r/flockyt/mosdns-x) · [下载发行包](https://github.com/Flock-YT/mosdns-x/releases) · [部署与升级](docs/deployment.md) · [控制台配置](docs/console.md) · [更新日志](CHANGELOG.md) · [参与开发](CONTRIBUTING.md)

![运行概览，展示最近 24 小时查询趋势、峰值、用户排行、域名排行和最频繁的上游](docs/images/overview.png)

<details>
<summary>查看更多截图 · 流量分析、域名排行、用户管理、查询日志、安全监控</summary>

所有截图均来自离线预览，使用模拟请求和示例域名。

| 流量趋势、访问热力图与缓存 | 域名排行与请求占比 |
| --- | --- |
| [![流量分析](docs/images/analysis.png)](docs/images/analysis.png) | [![域名排行](docs/images/ranking.png)](docs/images/ranking.png) |

![用户的查询次数、最近访问时间、启用状态与凭证管理](docs/images/users.png)

![查询日志中的请求 IP、归属地和缓存命中情况](docs/images/logs.png)

![安全监控中的用户公网 IP、非 DoH 来源 IP、归属地和访问次数](docs/images/security.png)

</details>

## 运行方式与数据管理

- 直接使用[纯 DNS 示例](docs/dns-only.yaml)启动，无需管理员账号。在已有面板配置顶层加入 `mode: dns_only` 并重启，可以保留用户鉴权、可信反向代理和查询统计，同时关闭管理端口。详见[切换与鉴权](docs/dns-only.md)。
- 两种模式默认保存[运行日志](docs/runtime-logs.md)。可在面板按时间、级别、插件或关键词检索。独立的 `runtime-data/settings.yaml` 控制入库和保留策略，默认 7 天、64 MiB。主配置可以只读。
- 新查询明细按用户、服务和精确域名建立索引，旧分段仍可查询。三个插件支持[增量持久化和旧快照迁移](docs/plugin-state.md)。

## 与上游主分支的区别

本仓库由 Flock-YT 独立维护。下表以 [pmkol/mosdns-x 主分支](https://github.com/pmkol/mosdns-x/tree/main) 的共同基线 [v26.05.25 · 10d52d1](https://github.com/pmkol/mosdns-x/tree/10d52d14255b97f73ff90e5d68705f240b20d071) 为准。维护版从 v1.2.7 之后采用[日历版本（CalVer）](docs/release.md)，按北京时间标记为 `vYYYY.MM.DD`，同日第二版起追加 `.2`、`.3` 等序号。历史版本和命令 `mosdns` 保持不变。

| 使用场景 | 上游基线 | Flock-YT 维护版 |
| --- | --- | --- |
| 常规 DNS 转发 | 插件流水线，支持 UDP、TCP、DoT、DoQ、DoH 和 DoH3 | 省略 `console` 时保留原监听方式 |
| 多用户接入 | 通过配置和插件设置规则 | 可选单管理员控制台，按专属链接识别用户，可自定义、更换或复制链接，也可停用或删除用户 |
| 排查异常流量 | 日志、指标及查询统计插件 | 按服务、用户和域名联动查询，展示趋势、热力图、失败排行、上游排行、转发详情、来源 IP 统计和管理审计 |
| 数据保留 | 按日志和插件配置管理 | 可单独关闭查询明细，网页调整明细与汇总保留期，默认 7 天和 30 天 |
| 转发与缓存 | 并行转发与缓存插件 | 增加智能上游选择、分支负载调度、活跃缓存续期和 ECS 缓存 |
| 规则维护 | 既有配置与匹配机制 | 增加参数展开、请求标签、IP 信息标记、热门域名记录 |

> **启用控制台后请检查各监听的访问范围。** DoH、DoH3 和可信 HTTP 回源仍逐次验证用户凭证。UDP、TCP、DoT、DoQ 可与它们共存，这些入口不验证用户链接。请通过绑定地址、网络隔离和防火墙限制来源，避免开放递归解析。

自 v1.2.4 起，使用[多服务统计](docs/console.md#multi-server)时可在 `servers[]` 中添加 `name`。未填写时面板显示 `exec`，同名服务自动编号。纯非 DoH 部署可省略 `console.public_url`。**v1.2.3 不支持这些配置**，请保留示例中 `name` 和第二个服务的注释。

v1.2.7 在「运行概览」和「排行榜」中新增「最频繁的上游」，按请求次数排序，显示失败率和成功请求的平均延迟。上游统计从升级后开始，随查询明细保留和清除。

从 v1.2.6 起，查看查询日志或安全监控时，面板会自动显示[公网 IP 归属地](docs/console.md#ip-locations)。从 v1.2.7 起，还可在「解析详情」中点击小眼睛查看返回地址的归属地。默认使用 IP2Location.io 免密钥接口，网段结果最多缓存 30 天。管理员可在 Web UI [配置其他 HTTPS 接口](docs/location-provider.md)，通过字段映射或 JavaScript 处理请求和响应。自定义接口默认不缓存，失败时不回退。私网地址不外查，DNS 解析不依赖此服务。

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

**使用 Web 控制台** 时，从使用相同管理库的旧版本升级可沿用用户、链接和设置。首次启用多服务统计时，查询明细、汇总和 IP 统计从零开始，旧文件保留在原目录。从 v1.1.0 及更早版本升级需[备份并准备空数据目录](docs/console.md#配置与升级)。

**选择面板访问方式**时，默认可从本机打开 `http://127.0.0.1:9090`。从 v1.2.5 起，还可以[直接提供 HTTPS 或显式开启局域网 HTTP](docs/console.md#panel-direct)，无需部署代理。面板与 DNS 分别配置。

**由 Caddy 或 Nginx 管理证书**时，参见[可信反向代理配置](docs/console.md#proxy)。代理对外提供 HTTPS，面板和 DNS 可分别通过回环地址、[Docker 私网](docs/deployment.md#proxy-docker)或 Unix 套接字接收 HTTP 请求。面板和 DNS 都使用 HTTP 回源时，mosdns-x 无需挂载证书和私钥，仍会逐次校验 Token。v1.2.3 不支持该模式。

**由 mosdns-x 直接提供 DoH** 时，先准备域名、可信证书与私钥。复制示例，修改 `console.public_url`、证书路径、监听端口与上游。示例中 Web 面板和管理 API 只监听 `127.0.0.1:9090`，对外仅开放 DNS 查询的 `8443/TCP`（DoH2）和 `8443/UDP`（DoH3）。面板端口须与 DNS 监听端口、DNS 对外端口分开，登录后可在「系统设置」中核对。

```sh
umask 077
cp docs/console.yaml private.yaml
./mosdns hash-password
# 将输出的完整哈希填入 private.yaml 的 console.password_hash，确认域名和证书路径
./mosdns start -c private.yaml
```

`console.username` 默认为 `root`。改成 `admin` 后仅接受 `admin`。密码可选用 `console.password_hash` 或明文 `console.password`，必须且只能设置一个。更改配置后重启生效。

打开 [本机控制台](http://127.0.0.1:9090/)，输入账号和原始密码，登录后选择「添加用户」。输入用户名，可自定义 Token，留空则随机生成。保存后即可复制链接，填入该用户各台设备的加密 DNS 设置。设备需支持自定义 DoH 路径。在「用户管理」中可随时查看、复制链接或更换 Token。更换后原链接立即失效。

### Docker 镜像

[Docker Hub](https://hub.docker.com/r/flockyt/mosdns-x) 和 [GHCR](https://github.com/Flock-YT/mosdns-x/pkgs/container/mosdns-x) 提供相同的 Linux amd64、arm64 镜像。可直接下载正式版并检查版本。

```sh
docker pull flockyt/mosdns-x:v2026.12.31.2
docker run --rm flockyt/mosdns-x:v2026.12.31.2 version
```

也可使用 `ghcr.io/flock-yt/mosdns-x:v2026.12.31.2`。`docker pull flockyt/mosdns-x` 会下载最高正式版。生产环境建议固定完整版本号，方便回滚。

### Linux Docker Compose

在源码根目录按[容器部署步骤](docs/deployment.md#docker)准备 `runtime/config.yaml`、证书、私钥和数据目录，然后执行以下命令。以下示例使用 v2026.12.31.2 镜像。

```sh
export MOSDNS_IMAGE=flockyt/mosdns-x:v2026.12.31.2
docker compose pull mosdns
docker compose run --rm --pull never mosdns hash-password
# 将完整输出填入 runtime/config.yaml 的 console.password_hash
docker compose up -d --no-build --pull never
```

管理端口默认只监听回环地址。远程管理可使用[原生 HTTPS](docs/console.md#panel-direct)、[SSH 隧道](docs/deployment.md#remote) 或 [HTTPS 反向代理](docs/console.md#proxy)。请勿将带凭证的请求路径写入公开日志。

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
