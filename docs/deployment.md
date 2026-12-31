# 部署、验证与升级

> [!WARNING]
> **⚠️ v2026.12.31.2 破坏性更新**　升级前请停机备份，为每个实例准备独立可写的 `state_dir`。Compose 用户需新增 `/config/runtime-data` 可写挂载。三个插件迁移后不再更新旧 JSON。请先阅读[升级与回滚步骤](../CHANGELOG.md#v202612312)。

[返回首页](../README.md) · [示例配置](console.yaml) · [控制台与代理](console.md)

## 选择发行包

| 平台 | ZIP 文件的目标名 |
| --- | --- |
| Linux x86-64 | `linux-amd64`，确认 CPU 支持 x86-64-v3 后也可选 `linux-amd64-v3` |
| Linux ARM | `linux-arm64` 或 `linux-arm-5`、`linux-arm-6`、`linux-arm-7` |
| Linux 其他架构 | `linux-mipsle-softfloat`、`linux-mips64le-hardfloat`、`linux-ppc64le` |
| macOS | Apple 芯片选 `darwin-arm64`，Intel 选 `darwin-amd64` |
| Windows、FreeBSD | `windows-amd64`、`freebsd-amd64` |

发行包名为 `mosdns-目标名.zip`。命令行示例使用 POSIX shell，Windows 可执行文件为 `mosdns.exe`。macOS 可用 `shasum -a 256 文件名`，Windows PowerShell 可用 `Get-FileHash 文件名 -Algorithm SHA256`，逐字对照同版 `SHA256SUMS`。校验不一致时停止安装。

## 二进制常驻运行

先按照 [README](../README.md#快速部署) 在前台验证。以下示例使用直连模式，程序按工作目录解析证书和私钥，`console.data_dir` 相对于主配置文件解析。新建专用的低权限用户，让它可以读取证书、私钥和配置，仅对数据目录授予写权限。配置文件包含管理员凭据，请限制读取权限。面板和 DNS 均由代理管理证书时，参见[可信反向代理](console.md#proxy)，无需给 mosdns-x 读取证书和私钥的权限。

例如在使用 systemd 的 Linux 主机上，预先创建 `mosdns` 用户和组，将程序放入 `/usr/local/bin/mosdns`，配置和证书放入 `/etc/mosdns`，把 `console.data_dir` 设为 `/var/lib/mosdns/console-data`，将主配置的 `state_dir` 设为 `/var/lib/mosdns/runtime-data`。升级已有实例时保留原管理目录和密钥，另选独立的运行目录。以下管理命令按 root 身份执行。

```sh
install -d -o mosdns -g mosdns -m 0700 /var/lib/mosdns
/usr/local/bin/mosdns hash-password
# 将完整输出填入 /etc/mosdns/config.yaml 中的 console.password_hash
```

将下面的内容保存为 `/etc/systemd/system/mosdns-x.service`。

```ini
[Unit]
Description=mosdns-x DNS forwarder
After=network-online.target
Wants=network-online.target

[Service]
User=mosdns
Group=mosdns
WorkingDirectory=/etc/mosdns
ExecStart=/usr/local/bin/mosdns start -c config.yaml
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
UMask=0077

[Install]
WantedBy=multi-user.target
```

```sh
systemctl daemon-reload
systemctl enable --now mosdns-x
systemctl status mosdns-x
journalctl -u mosdns-x -n 50
```

### Linux 与 OpenWrt 面板直连

以下[面板直连方式](console.md#panel-direct)需要 v1.2.5 或更高版本。修改前备份配置并保留 SSH 连接，验证新入口可登录后再移除旧的管理站点。保留 DNS 站点和监听配置。

- **Linux / systemd**　按原生 HTTPS 示例配置 `console.cert`、`console.key` 和 `console.listen`。确保服务账号可读取证书及私钥，执行 `systemctl restart mosdns-x`，使用证书对应域名和面板端口登录。证书续签后同样需要重启。
- **OpenWrt 原生二进制**　先确认路由器管理网 IP 和空闲 TCP 端口。使用仓库的启动脚本时，默认配置为 `/etc/mosdns/config.yaml`。将 `console.listen` 设为实际地址（如 `192.168.1.1:9090`），设置 `console.allow_insecure_http: true`。仅允许可信管理网访问。若脚本安装为 `/etc/init.d/mosdns`，执行 `/etc/init.d/mosdns restart` 后直接打开 `http://192.168.1.1:9090`。明文模式会暴露传输中的凭据，不要开放给访客网络或 WAN。

<a id="docker"></a>
## Docker 与 Compose

以下示例适用于 Linux Docker Engine 和 Compose v2 及以上。使用主机网络，使容器内的回环监听可由宿主机访问。无需 `ports` 映射。其他平台的容器网络可能经过虚拟机，建议使用对应的原生发行包。主机网络会共享宿主机端口，请检查冲突和防火墙。若代理和 mosdns-x 分别运行在独立容器中，可直接采用 [Docker 私网回源](#proxy-docker)，跳过复制证书和私钥的步骤。

### 1. 准备运行目录

在带 [compose.yaml](../compose.yaml) 的目录内执行。全新安装时执行一次，升级时保留已有文件。示例使用当前非 root 用户的 UID 和 GID 运行服务，可改用专用用户。

```sh
umask 077
mkdir -p runtime/console-data runtime/runtime-data
cp docs/console.yaml runtime/config.yaml
cp /path/to/fullchain.pem runtime/fullchain.pem
cp /path/to/privkey.pem runtime/privkey.pem
printf 'MOSDNS_UID=%s\nMOSDNS_GID=%s\n' "$(id -u)" "$(id -g)" > .env
```

请替换示例证书路径。在 `runtime/config.yaml` 中将 `public_url` 改为实际地址，核对上游。管理端保持 `127.0.0.1:9090`，数据目录保持 `./console-data`。宿主机的 `runtime/` 只读挂载到 `/config`，其下的 `console-data/` 和 `runtime-data/` 分别挂载为可读写目录。运行日志设置写入 `runtime-data/settings.yaml`，切换模式时应保留这两个目录。使用文件日志或其他持久化插件时也要为它们指定可写路径。镜像默认时区为 UTC。

**使用 Host 网络直连面板**时，请使用 v1.2.5 或更高版本。使用局域网 HTTP 时填宿主机实际私网 IP，不能填 `0.0.0.0`，无需映射端口。使用原生 HTTPS 时将证书和私钥放入 `runtime/` 并设置容器内路径，如 `/config/admin-fullchain.pem` 和 `/config/admin-privkey.pem`，确保容器用户可读。修改后重启容器。

如需沿用 **v1.2.3** 镜像，请保留示例中 `name` 和第二个服务的注释，并填写 `console.public_url`。如需为服务命名或在控制台中接入普通 DNS，请使用支持[多服务统计](console.md#multi-server)的 v1.2.4 或更高版本。

### 2. 选择镜像来源

**使用已发布的镜像**时，选择包含 `hash-password` 的版本。v1.1.0 及更早版本请使用对应的旧版配置和文档。可在 [Releases](https://github.com/Flock-YT/mosdns-x/releases) 确认目标版本。将以下一行加入 `.env`，按需替换版本号，然后执行 `docker compose pull mosdns`。

```dotenv
MOSDNS_IMAGE=flockyt/mosdns-x:v2026.12.31.2
```

[Docker Hub](https://hub.docker.com/r/flockyt/mosdns-x) 和 GHCR 提供相同的 Linux amd64、arm64 镜像。如需切换到 GHCR，将地址改为 `ghcr.io/flock-yt/mosdns-x:v2026.12.31.2`。Release 页面先于镜像发布，若刚发布的标签仍无法拉取，可查看[同步进度](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml)。

`latest` 跟随最高正式版。alpha、beta 和 rc 预发布版必须指定完整版本号。为便于回滚，建议固定版本。仓库更新不会自动替换运行中的容器，升级请按[备份、升级与回滚](#备份升级与回滚)操作。

**本地构建**时使用完整源码，移除 `.env` 中的远程镜像设置并执行 `unset MOSDNS_IMAGE`。若改动过前端，先在源码根目录运行 `go generate ./web`，再执行 `docker compose build`。

### 3. 配置账号并启动

`console.username` 默认是 `root`，可以改成 `admin` 等自定义账号。按提示输入原始密码两次，复制输出的哈希到宿主机配置文件。如果使用明文，请改用 `console.password`，删除 `console.password_hash` 并跳过哈希生成步骤。

```sh
docker compose run --rm --pull never mosdns hash-password
# 将完整输出填入 runtime/config.yaml 的 console.password_hash
docker compose up -d --no-build --pull never
docker compose ps
docker compose logs --tail 40 mosdns
```

更改账号或密码时，编辑宿主机的 `runtime/config.yaml` 后执行 `docker compose restart mosdns`。主配置保持只读。

如果只使用 Docker CLI，可在相同目录直接构建并运行。以下命令与 Compose 方案二选一，需使用非 root 用户准备好上述运行目录。

```sh
docker build -t mosdns-x:local .
run_dns() {
  docker run --rm -it --network host --read-only --cap-drop ALL \
    --security-opt no-new-privileges --user "$(id -u):$(id -g)" \
    -v "$PWD/runtime:/config:ro" -v "$PWD/runtime/console-data:/config/console-data:rw" \
    -v "$PWD/runtime/runtime-data:/config/runtime-data:rw" \
    mosdns-x:local "$@"
}
run_dns hash-password
# 将完整输出填入 runtime/config.yaml 的 console.password_hash
run_dns start -c config.yaml
```

<a id="proxy-docker"></a>
### Docker 私网回源

**此示例需要 v1.2.4 或更高版本。** 先按[同机 TCP 示例](console.md#proxy)配置面板和 DNS，保留原有的外部 HTTPS 地址、凭据和数据目录，再按下表调整。两个容器各有自己的回环地址，代理要通过服务名连接后端。

| 配置位置 | 管理站点 | DNS 站点 |
| --- | --- | --- |
| mosdns-x 的 `listen` 或 `addr` | `0.0.0.0:9090` | `0.0.0.0:8080` |
| 各自的 `reverse_proxy.trusted_proxies` | `["172.30.0.2"]` | `["172.30.0.2"]` |
| Caddy 的 `reverse_proxy` 上游 | `mosdns:9090` | `mosdns:8080` |

在仓库的 [compose.yaml](../compose.yaml) 中移除 mosdns 服务的 `network_mode: host`，将下面的网络和代理配置合并进去。保留 mosdns 的镜像、运行身份、数据挂载及安全选项。将[示例 Caddyfile](console.md#proxy)保存到运行目录旁的 `./Caddyfile`，更换两个上游，保留请求头。根据实际网段和公开端口调整示例。

```yaml
services:
  mosdns:
    networks: [dns_backend]
  caddy:
    image: caddy:2-alpine
    networks:
      dns_backend:
        ipv4_address: 172.30.0.2
    ports:
      - "80:80"
      - "443:443"
      - "8443:8443/tcp"
      - "8443:8443/udp"
    volumes:
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
      - caddy_data:/data
      - caddy_config:/config
networks:
  dns_backend:
    ipam:
      config:
        - subnet: 172.30.0.0/24
volumes:
  caddy_data:
  caddy_config:
```

仅 Caddy 发布端口和挂载证书存储。不要向宿主机映射 mosdns 的 HTTP 端口，也不要将无关容器加入该网络。为管理站点限制访问范围，保留 DNS 上游和自动签发证书所需的出站网络。确认 `runtime/` 中不再包含代理私钥。使用已有 Caddy 时沿用原有证书存储。

启动前执行 `docker compose config -q`，用 `docker compose ps` 检查实际端口。通过外部 HTTPS 站点执行[代理验收](console.md#验收与回退)。显式启用面板代理模式后，直接向后端发送普通 HTTP 请求会被拒绝，不能再用下面的直连隧道登录。

<a id="remote"></a>
## 远程访问与验收

若保留默认的本机 HTTP 面板，从管理员电脑连接服务器，保持隧道打开。将 `user@server` 替换为实际目标。

```sh
ssh -N -L 127.0.0.1:19090:127.0.0.1:9090 user@server
```

1. 在管理员电脑打开 [http://127.0.0.1:19090](http://127.0.0.1:19090)，确认可以登录。
2. 使用 `curl -sS -o /dev/null -w '%{http_code}\n' https://dns.example.com:8443/dns-query` 检查替换域名后的直连入口。缺少凭证应返回 `403`。如使用代理，还要检查代理规则。
3. 添加测试用户，在两台设备上配置同一条专属链接，分别查询一个未缓存的域名。检查两次查询是否都出现在该用户的日志中。停用该用户后再次测试，确认两台设备均无法使用该链接，且未自动回退到其他 DNS。
4. DoH 使用 TCP，DoH3 使用 UDP。示例对外端口为 8443。无需 DoH3 时移除相应监听，并关闭对应 UDP 入口。

仅提供 UDP、TCP、DoT 或 DoQ 时，管理员登录后可直接按服务检查流量，无需生成用户链接。只放行预期客户端所在网络。混合部署时验证 DoH 拒绝无凭证请求，并逐一检查普通 DNS 监听的可访问范围和来源 IP 统计。参见[多服务配置](console.md#multi-server)。

## 备份、升级与回滚

使用[纯 DNS 模式](dns-only.md)、[运行历史](runtime-logs.md)、[自定义 IP 归属地](location-provider.md)和[插件增量存储](plugin-state.md)时，请使用包含这些功能的构建。旧镜像不识别新增字段。升级前停机备份主配置、原程序、插件旧快照、整个控制台目录及配套密钥。已使用运行目录时一并备份。Compose 升级需先创建宿主机 `runtime/runtime-data`、赋予进程用户写权限，再按新挂载重建容器。

新版首次打开管理库会移除旧的四个月归属地缓存，保留用户与统计。回滚时使用旧程序及匹配的配置与备份，重新核对已撤销的链接和防火墙。旧版无法识别 `mode: dns_only`，恢复带有 `console` 的旧配置可能会重新开放面板。弃用或还原备份时请单独处理归属地缓存的到期和清理。

首次启用多服务统计前，核对主文件和所有 `include` 中的普通 DNS 监听。它们可与 DoH 同时启动，且不验证用户链接。沿用现有管理库和密钥时，原用户、设置和审计保留。日志与汇总改写入 `statistics-v2/`，首次从零开始。旧 `statistics/` 仍占用磁盘，不随新面板清除。备份和回滚请覆盖整个数据目录。

从 v1.1.1、v1.2.0、v1.2.1 或 v1.2.2 升级到 v1.2.3 可继续使用原数据目录，请先核对[端口配置](console.md#面板和-dns-端口)。回滚到 v1.1.1 时请恢复升级前的快照，旧版无法读取新版写入的查询明细。

从数据库保存管理员密码的版本升级时，请在备份后按[控制台升级说明](console.md#配置与升级)配置账号与密码，使用新的空数据目录，重新添加用户并分发链接。新版不会迁移旧库。Compose 部署可在停机后将原 `runtime/console-data` 移至受保护的备份位置，再创建同名空目录并确认容器用户可写。

1. 记录当前版本与镜像标签，阅读目标版本的[升级说明](../CHANGELOG.md)。停止服务，备份原程序、配置、证书和完整数据目录，限制备份访问权限。
2. 二进制部署只替换程序。Compose 部署修改 `.env` 的完整镜像标签并执行 `docker compose pull mosdns`，或更新源码后重新构建本地镜像。运行 `docker compose up -d --no-build --pull never`。
3. 检查版本、管理员登录、授权与拒绝请求。容器可运行 `docker compose exec mosdns /usr/local/bin/mosdns version`。
4. 回滚前停止新服务，再恢复原程序、配置和匹配的数据快照。旧快照可能重新启用已撤销的凭证，先核对权限再开放流量。回退到不支持控制台的上游时，先隔离匿名入口。
