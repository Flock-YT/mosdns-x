# 部署、验证与升级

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

先按照 [README](../README.md#快速部署) 在前台验证。程序会按工作目录解析证书和私钥，`console.data_dir` 相对于主配置文件解析。新建专用的低权限用户，让它可以读取证书、私钥和配置，仅对数据目录授予写权限。配置文件包含管理员凭据，请限制读取权限。

例如在使用 systemd 的 Linux 主机上，预先创建 `mosdns` 用户和组，将程序放入 `/usr/local/bin/mosdns`，配置和证书放入 `/etc/mosdns`，把 `console.data_dir` 改为 `/var/lib/mosdns`。以下管理命令按 root 身份执行。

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

<a id="docker"></a>
## Docker 与 Compose

以下示例适用于 Linux Docker Engine 和 Compose v2 及以上。使用主机网络，使容器内的回环监听可由宿主机访问。无需 `ports` 映射。其他平台的容器网络可能经过虚拟机，建议使用对应的原生发行包。主机网络会共享宿主机端口，请检查冲突和防火墙。

### 1. 准备运行目录

在带 [compose.yaml](../compose.yaml) 的目录内执行。全新安装时执行一次，升级时保留已有文件。示例使用当前非 root 用户的 UID 和 GID 运行服务，可改用专用用户。

```sh
umask 077
mkdir -p runtime/console-data
cp docs/console.yaml runtime/config.yaml
cp /path/to/fullchain.pem runtime/fullchain.pem
cp /path/to/privkey.pem runtime/privkey.pem
printf 'MOSDNS_UID=%s\nMOSDNS_GID=%s\n' "$(id -u)" "$(id -g)" > .env
```

请替换示例证书路径。在 `runtime/config.yaml` 中将 `public_url` 改为实际地址，核对上游。管理端保持 `127.0.0.1:9090`，数据目录保持 `./console-data`。宿主机的 `runtime/` 只读挂载到 `/config`，其下的 `console-data/` 单独读写。使用文件日志或其他持久化插件时也要为它们指定可写路径。镜像默认时区为 UTC。

### 2. 选择镜像来源

**使用已发布的镜像**时，选择包含 `hash-password` 的版本。v1.1.0 及更早版本请使用对应的旧版配置和文档。可在 [Releases](https://github.com/Flock-YT/mosdns-x/releases) 确认目标版本。将以下一行加入 `.env`，按需替换版本号，然后执行 `docker compose pull mosdns`。

```dotenv
MOSDNS_IMAGE=flockyt/mosdns-x:v1.2.3
```

[Docker Hub](https://hub.docker.com/r/flockyt/mosdns-x) 和 GHCR 提供相同的 Linux amd64、arm64 镜像。如需切换到 GHCR，将地址改为 `ghcr.io/flock-yt/mosdns-x:v1.2.3`。Release 页面先于镜像发布，若刚发布的标签仍无法拉取，可查看[同步进度](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml)。

`latest` 跟随最高正式版。候选版必须指定完整版本号。为便于回滚，建议固定版本。仓库更新不会自动替换运行中的容器，升级请按[备份、升级与回滚](#备份升级与回滚)操作。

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

更改账号或密码时，编辑宿主机的 `runtime/config.yaml` 后执行 `docker compose restart mosdns`。无需让容器写入配置文件。

如果只使用 Docker CLI，可在相同目录直接构建并运行。以下命令与 Compose 方案二选一，需使用非 root 用户准备好上述运行目录。

```sh
docker build -t mosdns-x:local .
run_dns() {
  docker run --rm -it --network host --read-only --cap-drop ALL \
    --security-opt no-new-privileges --user "$(id -u):$(id -g)" \
    -v "$PWD/runtime:/config:ro" -v "$PWD/runtime/console-data:/config/console-data:rw" \
    mosdns-x:local "$@"
}
run_dns hash-password
# 将完整输出填入 runtime/config.yaml 的 console.password_hash
run_dns start -c config.yaml
```

<a id="remote"></a>
## 远程访问与验收

从管理员电脑连接服务器，保持隧道打开。将 `user@server` 替换为实际目标。

```sh
ssh -N -L 127.0.0.1:19090:127.0.0.1:9090 user@server
```

1. 在管理员电脑打开 [http://127.0.0.1:19090](http://127.0.0.1:19090)，确认可以登录。
2. 使用 `curl -sS -o /dev/null -w '%{http_code}\n' https://dns.example.com:8443/dns-query` 检查替换域名后的直连入口。缺少凭证应返回 `403`。如使用代理，还要检查代理规则。
3. 添加测试用户，在两台设备上配置同一条专属链接，分别查询一个未缓存的域名。检查两次查询是否都出现在该用户的日志中。停用该用户后再次测试，确认两台设备均无法使用该链接，且未自动回退到其他 DNS。
4. DoH 使用 TCP，DoH3 使用 UDP。示例对外端口为 8443。无需 DoH3 时移除相应监听，并关闭对应 UDP 入口。

## 备份、升级与回滚

从 v1.1.1、v1.2.0、v1.2.1 或 v1.2.2 升级到 v1.2.3 可继续使用原数据目录，请先核对[端口配置](console.md#面板和-dns-端口)。回滚到 v1.1.1 时请恢复升级前的快照，旧版无法读取新版写入的查询明细。

从数据库保存管理员密码的版本升级时，请在备份后按[控制台升级说明](console.md#配置与升级)配置账号与密码，使用新的空数据目录，重新添加用户并分发链接。新版不会迁移旧库。Compose 部署可在停机后将原 `runtime/console-data` 移至受保护的备份位置，再创建同名空目录并确认容器用户可写。

1. 记录当前版本与镜像标签，阅读目标版本的[升级说明](../CHANGELOG.md)。停止服务，备份原程序、配置、证书和完整数据目录，限制备份访问权限。
2. 二进制部署只替换程序。Compose 部署修改 `.env` 的完整镜像标签并执行 `docker compose pull mosdns`，或更新源码后重新构建本地镜像。运行 `docker compose up -d --no-build --pull never`。
3. 检查版本、管理员登录、授权与拒绝请求。容器可运行 `docker compose exec mosdns /usr/local/bin/mosdns version`。
4. 回滚前停止新服务，再恢复原程序、配置和匹配的数据快照。旧快照可能重新启用已撤销的凭证，先核对权限再开放流量。回退到不支持控制台的上游时，先隔离匿名入口。
