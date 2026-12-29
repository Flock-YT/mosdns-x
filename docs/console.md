# mosdns-x Web 控制台

控制台由一名管理员维护。管理员为每位用户签发一条 DoH 或 DoH3 专属链接，用户无需注册账号。同一用户的多台设备共用链接，管理员可以按用户查看查询量、常用域名和最近查询时间，随时查看、复制、更换或停用链接。

**在主配置中添加 `console` 会为整个实例启用严格白名单。** 本机和内网同样需要凭证。未配置 `console` 的实例保留原来的监听和访问行为。显式写入空的 `console:`、`console: null` 或 `console: {}` 会阻止启动。

## 首次启动

下面以直连为例。若由 Caddy 或 Nginx 管理证书，请按[可信反向代理](#proxy)替换监听配置，并通过管理站点的 HTTPS 地址登录。

1. 准备客户端信任的 HTTPS 证书、私钥和指向服务器的域名。将[示例配置](console.yaml)另存为 `config.yaml`。替换 `public_url`、证书路径、监听端口及上游地址。示例的 8443/TCP 用于 DoH，8443/UDP 用于 DoH3。只使用 DoH 时可以移除 DoH3 监听。
2. 运行 `./mosdns hash-password`，按提示输入两次管理员密码。终端不会回显输入。将输出的整行哈希复制到主配置文件。以下示例只展示登录字段，保留示例中的地址和其他设置。

   ```yaml
   console:
     username: admin
     password_hash: '<替换为命令输出的完整哈希>'
   ```

   如需使用明文，将 `password_hash` 换成 `password` 并填写原始密码。两项只能保留一项。密码必须是 12 至 256 字节的 UTF-8 单行文本，不能全为空白。请为 YAML 字符串加引号，尤其是纯数字密码。

3. 运行 `./mosdns start -c config.yaml`。首次启动自动在空数据目录创建数据库。在服务器本机打开 [管理控制台](http://127.0.0.1:9090/)，输入账号和原始密码。省略 `username` 时使用 `root`，上例仅接受 `admin`。远程使用时可以通过 SSH 本地端口转发访问，或按下文配置 HTTPS 反向代理。
4. 选择「添加用户」，输入用户名。建议将 Token 留空，系统会生成 43 位随机值。自定义 Token 时只填写链接的最后一段，长度为 8 到 128 位，可使用英文字母、数字、短横线和下划线，区分大小写。请勿使用姓名等容易猜到的值，也不要复用已泄露的 Token。
5. 选择「保存」即可完成配置，无需等待设备查询。复制形如 `https://dns.example.com:8443/dns-query/<Token>` 的完整链接，填入该用户每台设备的加密 DNS 设置。设备需支持自定义 DoH 路径。

## 面板和 DNS 端口

登录后可在「系统设置」的「服务监听」查看以下配置。代理入口会标注「HTTP 回源」和实际监听地址。修改配置文件后重启服务生效。

| 用途 | 示例 | 配置项 |
| --- | --- | --- |
| Web 面板和管理 API | `127.0.0.1:9090`，仅本机 TCP | `console.listen` |
| DNS 查询 | `:8443`，DoH2 用 TCP，DoH3 用 UDP | `servers[].listeners[].addr` |
| 生成用户专属链接 | `https://dns.example.com:8443/dns-query` | `console.public_url` |

启用控制台时，TCP 和 UDP 监听须指定固定端口，不能用 `:0` 随机分配。面板端口不能与任一 DNS 监听端口或 DNS 对外端口相同，即使监听 IP 或传输协议不同。升级前若有冲突，可单独修改 `console.listen`，例如改为 `127.0.0.1:19090`，已有用户链接不受影响。

直连时，DNS 对外端口与监听端口一致。经反向代理时两者可以不同，例如对外使用 HTTPS 默认端口 443，回源到 8443。此时将 `console.public_url` 设为 `https://dns.example.com/dns-query`。修改对外地址后，需将新链接更新到用户设备。

## 管理专属链接

- 在「用户管理」中选择「查看链接」，即可查看当前 Token 和复制完整链接。已启用的用户即使没有查询记录也可使用链接。最近查询时间只反映使用情况。
- 选择「更换 Token」，输入新值或留空随机生成。确认更换后，原链接立即失效，请更新所有设备。历史统计和启停状态保留。仅查看、复制或改名不影响链接。
- 不同用户的 Token 不能重复，停用用户的 Token 仍被占用。链接泄露或设备遗失时请立即更换。停用、更换和删除都会影响该用户所有设备的后续请求，已有的 HTTP 连接也会重新校验。设备仍可使用本地缓存的 DNS 结果，直到缓存到期。

任何持有者的请求都会计入该用户，请勿跨用户共享。比如张三的手机查询 3 次、电脑查询 2 次，控制台会在张三名下显示 5 次查询。按用户统计不改变现有 DNS 规则，设备仍可能因来源 IP 不同而命中不同规则。

管理员可使用 `POST /api/v1/users` 创建用户，或使用 `POST /api/v1/users/{id}/reset` 更换 Token。两者均接受可选的 `token` 字段，省略或传空字符串时随机生成。使用 `POST /api/v1/users/{id}/reveal` 可以读取当前链接。这些操作都需要管理员会话、同源请求和 CSRF 令牌，返回的 `url` 字段包含完整链接。用户列表和审计记录不包含 Token 字段。

## 配置与升级

**从 v1.1.1、v1.2.0、v1.2.1 或 v1.2.2 升级到 v1.2.3** 可沿用控制台数据目录和用户链接。请先核对[端口配置](#面板和-dns-端口)。升级前请停机备份。v1.1.1 无法读取新版写入的查询明细，回滚时请恢复匹配的升级前快照。

**从 v1.1.0 及更早版本升级** 需要新的控制台数据库。先停机并备份原配置和完整数据目录，保留旧目录以便回滚。将 `console.data_dir` 指向新的空目录，配置管理员凭据，再启动服务。遇到旧库、损坏的库或非空目录中缺少 `console.db` 时，服务拒绝启动，不会迁移或覆盖旧库。

新库的白名单为空，旧用户、链接、设置、审计和统计不会导入。请重新添加用户并分发链接。以后在同一个新版数据目录上更改管理员账号或密码，不影响现有链接。

脚本调用 `POST /api/v1/login` 时必须同时提交 `username` 和 `password`，即使使用默认账号也要显式提交 `root`。仅提交密码的旧请求将被拒绝。网页改密和 `POST /api/v1/password` 已移除。

管理接口改用 `/api/v1/users` 及其子路径，单个用户和用户列表的响应字段分别为 `user` 和 `users`。汇总和日志接口使用 `userId` 筛选，日志条目也使用 `userId`。请同步更新调用脚本。DoH 和 DoH3 专属链接的路径格式不变。

| 配置项 | 行为 |
| --- | --- |
| `console.username` | 唯一管理员账号，缺省为 `root`。区分大小写，不能留空、包含控制字符或带首尾空白。 |
| `console.password` | 明文密码。与 `password_hash` 二选一，没有默认密码。 |
| `console.password_hash` | Argon2id 哈希。建议使用 `mosdns hash-password` 生成，参数为 `m=32768,t=2,p=1`。 |
| `console.public_url` | 必填的外部 HTTPS 基础地址，包含实际对外端口，不含用户凭证、查询参数或片段。省略路径时使用 `/dns-query`。 |
| `console.listen` | 默认 `127.0.0.1:9090`。未配置 `console.reverse_proxy` 时只接受回环 IP 与端口。原生 Unix 套接字使用绝对路径并设置 `console.uds: true`。 |
| `console.data_dir` | 默认在主配置文件旁创建 `console-data`。相对目录以主配置文件所在目录为基准。证书与 include 等既有相对路径仍按服务工作目录解析。 |
| `servers[].listeners[]` | 直连使用 `doh`、`https`、`doh3` 或 `h3`，每个监听都需要 `cert` 和 `key`。HTTP 回源使用 `http` 和独立的 `reverse_proxy`。如填写 `url_path`，须与基础地址的路径相符。 |
| `api.http` | 旧的监控与调试端口，默认关闭。启用控制台后只能绑定回环 IP。管理页面使用单独端口，不要转发旧的调试接口。 |

- 切换前备份原配置，检查主文件与所有 `include`。仅在主配置定义 `console`。普通 UDP/TCP DNS、DoT、DoQ、未配置可信代理的 HTTP 或不明协议会使严格模式启动失败。上游解析协议不受此限制。
- 建议先在独立端口验证受保护的实例，再切换设备上的 DNS 设置。正式切换时关闭旧实例及匿名转发入口。白名单为空时所有 DNS 请求都返回 HTTP 403，仍可登录添加用户。
- 缺失、无效和停用的链接均返回 403。有效链接需发送 DNS 报文，GET 使用 `Accept: application/dns-message` 和 `?dns=` 参数，POST 使用 `Content-Type: application/dns-message`。在地址栏打开链接不能验证解析。
- 如需回滚，先把旧入口限制在可信网络，停止新实例，再恢复匹配的旧程序、配置和数据目录。恢复服务前核对白名单，避免已撤销的链接重新生效。

## 管理安全和反向代理

使用其他工具生成哈希时，请使用 Argon2id v19 的 PHC 格式，参数顺序为 `m,t,p`。为限制每次登录的资源消耗，内存范围为 8192 至 131072 KiB，迭代次数为 1 至 6，并行度为 1 至 8。盐为 8 至 64 字节，摘要为 16 至 64 字节，均使用无填充的标准 Base64。原始密码仍须满足上述长度和格式要求。

修改或忘记密码时，更新主配置文件中的密码或哈希并重启。会话最长 12 小时，重启后需重新登录。旧命令 `admin-password` 已停用。`mosdns hash-password` 只输出哈希，不修改配置或数据库。自动部署可使用 `mosdns hash-password --password-stdin` 从受保护的标准输入读取一行密码。

请限制配置文件、配置转换输出和备份的读取权限。转换含管理员凭据的配置时，程序以 `0600` 创建输出文件。用其他身份运行服务时，请确认该身份有权读取配置。不要将真实密码或哈希放入命令行参数、日志或版本库。启用控制台时，如密码缺失、两项同时设置或哈希格式不受支持，服务将在打开数据库前报错。

<a id="proxy"></a>
## 可信反向代理

**以下配置需要支持 `reverse_proxy` 的版本，v1.2.3 不适用。** 客户端继续使用原有 HTTPS 链接。代理处理 TLS，在隔离的本机或私网上通过 HTTP 将面板请求和 DNS 查询送到两个独立的监听。一个 DNS 回源监听即可接收代理转发的 DoH2 和 DoH3。提供 DoH3 时，代理还需要启用 HTTP/3 并对外开放对应 UDP 端口。

### 同机 TCP

以[直连示例](console.yaml)为基础，保留管理员凭据、`data_dir`、插件和解析规则，合并以下字段。将原有的两个 TLS 监听替换为一个 HTTP 监听。面板和每个 DNS 监听分别决定是否开启代理模式，互不继承。

```yaml
console:
  listen: 127.0.0.1:9090
  public_url: https://dns.example.com:8443/dns-query
  reverse_proxy:
    trusted_proxies: ["127.0.0.1"]

servers:
  - exec: resolve
    listeners:
      - protocol: http
        addr: 127.0.0.1:8080
        get_user_ip_from_header: X-Real-IP
        reverse_proxy:
          trusted_proxies: ["127.0.0.1"]
          client_protocol_header: X-Client-HTTP-Version
```

- **连接来源**　`trusted_proxies` 填直接连接 mosdns-x 的 IP 或 CIDR，尽量只填单个代理 IP。即使 Caddy 通过 systemd 套接字转到本机 TCP，也要按最终 TCP 对端授权。信任回环地址意味着同机其他进程也能提交代理头，多用户主机建议改用下面的受限套接字。容器之间可用 [Docker 私网](deployment.md#proxy-docker)。
- **HTTPS 标记**　两个入口都要求可信代理覆盖 `X-Forwarded-Proto`，只接受单个 `https`。保留原始 Host（含非默认端口）、Origin、路径和查询参数。不要改写 Token 路径、缓存响应或回退到匿名解析。面板仍校验管理员会话、同源请求和 CSRF 令牌，DNS 仍对每个请求校验 Token。
- **客户端信息**　示例假设代理直接面向客户端。代理必须覆盖客户端自带的 IP 和版本头。配置 `get_user_ip_from_header` 后，该头必须恰好包含一个有效 IP，缺失、重复或包含地址链的请求会被拒绝。IP 供日志和插件使用，不参与 Token 授权。`client_protocol_header` 仅用于 DNS 统计，可省略。若前面还有 CDN，须单独核实代理采信的客户端地址，协议版本反映 CDN 到代理这一段。
- **配置限制**　`reverse_proxy` 仅适用于已启用控制台的实例。禁止空信任列表、全网通配和混用 IP 与套接字授权。HTTP 回源监听不能设置 `cert`、`key`，也不能启用 `kernel_tx`、`kernel_rx` 或 `proxy_protocol`。明文回源会携带凭证，禁止直接向公网发布。跨不可信网络时请继续使用带证书的 HTTPS 回源。

TCP 回源监听地址可用回环 IP、私有 IP 或通配地址和固定端口。只有在隔离的网络中才适合使用通配监听。`get_user_ip_from_header` 与 `client_protocol_header` 必须使用不同的头名，且不能占用 `X-Forwarded-Proto`。

### Caddy

将示例域名和端口换成实际值。管理站点只向管理员开放。Caddy 默认设置 `X-Forwarded-Proto`，请勿透传客户端提供的值。两个站点都使用 HTTP 回源，去掉原有的上游 TLS 配置。

```caddyfile
{
	log default {
		format filter {
			request>uri delete
		}
	}
}

admin.example.com {
	reverse_proxy 127.0.0.1:9090 {
		header_up Host {hostport}
	}
}

dns.example.com:8443 {
	reverse_proxy 127.0.0.1:8080 {
		header_up Host {hostport}
		header_up X-Real-IP {remote_host}
		header_up X-Client-HTTP-Version {http.request.proto}
	}
}
```

**保护专属链接。** 示例未开启站点访问日志，并从 Caddy 默认日志中去掉请求 URI。该过滤器影响整个实例，已有全局配置时请合并，并检查其他日志输出。上线前用无效的测试路径模拟回源失败，确认访问日志、错误日志、监控、CDN 和追踪系统均不保留完整路径或查询参数。

### Nginx

下列两段分别放在已有的 HTTPS 管理站点和 DNS 站点的 `server` 块中。两处的 `proxy_pass` 均省略 URI，保留原始请求路径和查询参数。以下 Linux 示例会丢弃 DNS 站点的访问日志与错误日志，避免写入 Token。需要排错时请使用能在落盘前去除请求路径的日志系统。

```nginx
# 管理站点
location / {
    proxy_pass http://127.0.0.1:9090;
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_cache off;
}
```

```nginx
# DNS 专用站点
access_log off;
error_log /dev/null;
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Client-HTTP-Version $server_protocol;
    proxy_cache off;
}
```

### 原生 Unix 套接字

如果代理直接连接 mosdns-x 创建的套接字，将上面同机示例的监听和代理配置换成下列内容，保留 `public_url` 等其他配置。Caddy 的两个上游分别改成 `unix//run/mosdns/panel.sock` 和 `unix//run/mosdns/doh.sock`，保留全部 `header_up` 行。不能把套接字路径当作 Host。

```yaml
console:
  listen: /run/mosdns/panel.sock
  uds: true
  reverse_proxy:
    trust_unix_socket: true

servers:
  - exec: resolve
    listeners:
      - protocol: http
        addr: /run/mosdns/doh.sock
        uds: true
        get_user_ip_from_header: X-Real-IP
        reverse_proxy:
          trust_unix_socket: true
          client_protocol_header: X-Client-HTTP-Version
```

此方式仅适用于 Unix 系统。预先创建专用目录，由 mosdns-x 运行账号拥有，使用仅该账号和代理共享的组。Linux 可将目录权限设为 `2750`，让新套接字继承目录属组。父目录不能允许组写入或其他用户访问，套接字权限为 `0660`。代理需能进入目录并连接套接字。容器部署时只共享该目录，确保两边的数字组 ID 一致。

面板与 DNS 必须使用不同的文件路径。不要使用抽象地址、符号链接或已有文件。若使用 `/run`，重启机器后需在服务启动前重新创建目录。异常退出后先核对文件类型和进程占用，勿直接删除正在使用的套接字。

### 保留 HTTPS 回源

若需兼容 v1.2.3 或回源链路跨越不可信网络，DNS 端保留带 `cert` 和 `key` 的 `doh` 监听，不设置 `reverse_proxy`。以下例子将该监听的 `addr` 设为 `127.0.0.1:18443`，对外仍由 Nginx 监听 8443，请替换域名和 CA 文件路径。需要客户端 IP 时在该 DNS 监听设置 `get_user_ip_from_header: X-Real-IP`，这种模式下仅从回环对端读取指定的头。

```nginx
# DNS 专用站点
access_log off;
error_log /dev/null;
location / {
    proxy_pass https://127.0.0.1:18443;
    proxy_ssl_server_name on;
    proxy_ssl_name dns.example.com;
    proxy_ssl_verify on;
    proxy_ssl_trusted_certificate /etc/ssl/certs/ca-certificates.crt;
    proxy_set_header Host $http_host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_cache off;
}
```

### 验收与回退

1. 保留原始配置、镜像和数据快照。通过 HTTPS 登录管理站点，创建临时用户，分别验证 DoH GET 和 POST。需要 DoH3 时用支持 HTTP/3 的客户端另测，核对请求 IP 和接入协议。
2. 检查未受信的来源、缺失 HTTPS 标记和无效 Token 均被拒绝。停用测试用户后，复用原连接的下一次查询也应返回 403。代理直接拦截的请求不会计入应用拒绝统计。
3. 所有 DNS 监听都改用 HTTP 回源并验证通过后，移除 mosdns-x 的证书挂载及为续签设置的重启任务。确认代理更换证书后，原用户链接可继续解析且 mosdns-x 无需重启。
4. 回退时恢复匹配版本、挂载、mosdns-x 的 TLS 监听与代理的 HTTPS 回源配置。验证回源证书和域名，核对已撤销的 Token 仍然无效。

## 使用统计和隐私

从「运行概览」选择「分析峰值」，点选用户查看域名，再去「查询日志」核实请求类型、响应码和时间。保留期内可自定义时段。「运行概览」和「用户管理」在页面可见时每 5 秒刷新，热力图按服务器本地时区显示。

「查询日志」的「协议」和「流量分析」的「接入协议」在直连时按 mosdns-x 实际协商的 HTTP 版本显示。若代理以 HTTPS 回源，显示的是回源协议。使用可信 HTTP 回源时，按 `client_protocol_header` 上报的客户端版本统计。`HTTP/2` 和 `HTTP/2.0` 记为 `DoH2`，`HTTP/3` 和 `HTTP/3.0` 记为 `DoH3`。未配置该头或值缺失、重复、无法识别时统一显示 `DoH`，不影响授权。旧记录保持原样。上游转发方式和缓存命中情况不会改变该字段。

「查询日志」中的「请求IP」与插件使用的客户端地址一致。悬停域名或用键盘聚焦域名可查看解析详情，触屏设备可点域名旁的帮助图标。点击域名仍可进入流量分析。详情按最终应答展示 CNAME 链、返回地址及每条应答记录的 TTL（秒）。若插件已移除 CNAME，日志只显示保留下来的记录。其他类型的超长记录值仅保留前 1024 字节。

- **传入 ECS** 仅在原始请求携带 ECS 时显示，保留原始前缀长度。请求未携带 ECS 时隐藏该行。
- **转发到上游的 ECS** 显示最终采用的分支在最后一次转发时实际使用的网段，反映插件的复写或归一化结果。两行各自按 ECS 网段标注 IPv4 或 IPv6，和请求 IP、查询类型无关。已转发但没有 ECS 时显示「未携带」，该分支未发起上游请求时显示「未转发」。缓存命中标识包括过期缓存命中，不计后台刷新。
- **转发到的上游** 显示本次请求转发到的域名或 IP 及端口。配置了不同的 `dial_addr` 时同时列出连接地址，例如 `dns.example.com:443（192.0.2.53:443）`。不会记录 DoH 路径、查询参数或身份凭据。上游使用域名时不会额外解析其 IP。
- `smart` 模式只显示选中的上游。串行转发显示最后一次，组内并发、并行规则和已启动的备用线路按分支顺序列出应答完成前发起的转发，并对相同地址去重。地址出现只代表已发起请求，可能包含失败或尚未返回的上游。若命中缓存的同时其他分支已发起转发，仍可看到这些地址。没有转发时显示「未转发」，旧版已转发但缺少地址的明细显示「未记录」。

「安全监控 → 用户公网 IP」跟随顶部时间范围，最多统计「查询明细保留天数」内仍可读取的明细。用户按公网 IP 数降序排列，展开一位用户可按请求数查看各地址。用户和地址分别按每页 10 条翻页。停用记录后不再新增，清除查询明细会一起清除公网 IP 记录，单独清除汇总统计不影响该面板。

统计使用查询日志的「请求IP」，每次已授权的 DoH、DoH2 或 DoH3 查询计一次，包括缓存命中和解析失败。并行上游、后台刷新、拒绝请求和格式错误不会额外计数。IPv4 映射地址与对应 IPv4 合并，IPv6 按完整地址区分。私网、回环、共享地址空间等非公网地址及缺少请求 IP 的旧记录不计入。使用反向代理时请按上文配置可信来源 IP，否则可能只看到代理地址或统计为零。多人共用出口或设备切换网络都会影响地址数，不能据此直接推断设备数。

「查询日志」中的「清除全部查询日志」会删除所有用户的全部查询明细，包括当前筛选范围和分页之外的记录，保留汇总统计。「系统设置 → 数据保留」中的「清除查询明细」和「清除汇总统计」各自只删除对应数据，不会提交未保存的保留设置。「本地存储」仍可同时清除两类数据。以上操作均需二次确认，清除后无法撤销。开启明细记录时，之后完成的新查询仍会出现在日志中。

在「排行榜」切换用户、查询域名或解析失败。搜索只在当前榜单内查找，并保留原排名和占比。点选一行会筛选其他榜单，再次点选或清除筛选即可恢复。每行右侧的日志按钮会打开对应明细，失败榜会同时筛选 `SERVFAIL`。分段色条的「其他」包含前三名以外的所有请求，包括未进入前 100 名的域名。

- 查询量按通过授权的外部 DNS 请求计数，含缓存命中。授权拒绝与格式错误单独统计。域名按原始查询名称归类，域名排行展示前 100 项。服务失败按 `SERVFAIL` 计，域名不存在单列到 `NXDOMAIN`。
- 汇总查询按整分钟向外对齐。P95 由延迟直方图估算。全局实时 QPS 基于最近 10 秒，不受历史筛选影响。缓存按插件实例的命中次数和调用次数计算，包含内部调用与过期命中，不代表某位用户的命中率。
- 域名排行按批次精确统计。每批最多处理 8,192 个不同域名，名称共用最多 256 KiB。超过上限时会在统计目录使用私有临时文件合并分段，文件随查询结束释放。请为长时段汇总预留额外磁盘空间。临时存储不足时汇总会报错。
- 「系统设置」中明细默认 7 天，可设 1 至 365 天。汇总默认 30 天，可设 1 至 3650 天。关闭明细只停止新增，已有明细按期限过期。缩短保留期或手动清理前需确认。延长保留期前先按原期限清理过期记录，清理失败时保留原设置。
- 请求 IP、ECS 和应答记录只写入查询明细，可能增加磁盘占用。汇总仍然保留用户和域名的关联。删除用户不会清空历史。清理统计不影响授权数据、最近 500 条管理审计、既有插件日志、缓存、外部备份或代理日志。数据库逻辑清理后，文件分段轮转时才可能释放磁盘空间。
- `console.db` 保存 Token 摘要及加密副本、用户、设置和审计记录，不保存管理员密码或哈希。`statistics/` 包含查询历史。控制台首次启动时在数据目录中生成独立密钥文件 `token.key`。修改管理员密码不影响链接。
- 停止服务后备份整个数据目录，并严格限制访问。持有数据库和密钥的人可还原 Token。已保存加密副本后，如果密钥丢失或不匹配，现有链接仍可解析，但创建、查看和更换链接会失败。请恢复匹配的 `token.key` 后重启服务。恢复旧数据库可能重新启用已撤销的凭证，请核对白名单。
- 统计异步批量写入。磁盘故障或队列满时会提示统计不完整，查询日志页在结果为空时也会显示写入故障。已授权解析继续工作。非正常退出可能丢失最后一批统计及未保存的最近查询时间。

## 构建与验证

仓库内包含预压缩的 `web/static`，直接执行 `go build -o mosdns .` 即可使用。修改前端后，需要用 Node.js 和 npm 重新生成资源。持续集成使用 Node.js 24。发布脚本会在交叉编译前统一生成一次。

安装前端依赖后，执行 `npm run preview:offline --prefix web` 可以生成独立的 `release/preview.html`。用浏览器打开即可体验模拟数据。预览中的操作只在内存中生效，刷新后重置。正式二进制不包含这些模拟数据。

```sh
go generate ./web
npm test --prefix web
go test ./...
go test -race ./...
go vet ./...
go build -o mosdns .
```

本机短测使用 macOS ARM64、回环 HTTP/2 复用连接、热缓存和固定应答，每组 300 QPS。两轮共 21,600 次正式查询均成功。下表为其中反向顺序的一轮，每组 3,600 次，另有 450 次预热。概览刷新通过每 5 秒请求管理接口模拟。

| 运行方式 | P95 / P99（毫秒） | 平均 CPU（单核） | 平均常驻内存 | 进程写入量 |
| --- | ---: | ---: | ---: | ---: |
| 旧配置，无控制台 | 0.704 / 1.397 | 8.57% | 25.24 MiB | 0 KiB |
| 白名单与统计 | 0.622 / 0.975 | 9.57% | 59.12 MiB | 8,160 KiB |
| 白名单、统计和概览刷新 | 0.642 / 1.110 | 10.20% | 60.20 MiB | 9,616 KiB |

每组约 12 秒。测试使用开发过程中的构建，启用控制台的两组都先登录过，常驻内存包含 Argon2id 校验时分配的内存。调度和缓存会影响结果，不能据此推断加速、长期磁盘用量或路由器容量。资源有限的设备请在目标硬件上评估，按需关闭查询明细或缩短保留期限。
