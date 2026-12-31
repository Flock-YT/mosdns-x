# 纯 DNS 模式

在主配置顶层写入 `mode: dns_only` 并重启。服务只绑定 DNS 监听，不启动 Web UI、管理 API、指标或调试端口。请移除非空的 `api.http`，否则会在监听前报错。省略 `mode` 保持原启动方式，是否开启面板仍由 `console` 决定。

## 全新部署

复制[完整示例](dns-only.yaml)到独立目录，核对上游和端口，再启动服务。默认仅在本机的 5533 端口接收 UDP 和 TCP 查询。

```sh
cp docs/dns-only.yaml config.yaml
./mosdns start -c config.yaml
# 另一个终端
dig @127.0.0.1 -p 5533 example.org
dig @127.0.0.1 -p 5533 example.org +tcp
```

没有 `console` 时，无需管理员或管理库。默认不采集面板 DNS 明细与统计，仍保存[运行日志](runtime-logs.md)。可在主配置用 `state_dir` 指定可写目录，默认是主配置文件旁的 `runtime-data`。切换模式时保留该目录。请给不同实例使用不同目录，避免与管理目录混用。

## 从面板切换并保留鉴权

1. 使用[面板配置](console.yaml)在受限的管理网络完成首次部署。通过 Web UI 添加用户、分发链接、设置查询明细开关和保留天数。请确保可正常解析。
2. 停止进程。保留 `console` 段、`console.data_dir`、`console.public_url`、原监听及运行目录。在主配置增加 `mode: dns_only`，移除独立的 `api.http`。重启后检查原管理端口已关闭，原有有效专属链接仍可查询。
3. 要修改用户、Token、统计策略或归属地配置，移除 `mode` 和可选的 `doh_token_auth`，恢复面板所需配置、密钥与管理网络限制，再重启。管理完成后可再次切换。两种模式不能同时打开同一管理库。

| 纯 DNS 主配置 | DoH 与 DoH3 访问 | DNS 查询统计 |
| --- | --- | --- |
| 省略 `console` 和 `doh_token_auth` | 直接查询基础路径 | 不创建面板统计库 |
| 保留 `console`，省略 `doh_token_auth` 或设为 `true` | 逐次校验 `基础路径/<Token>` | 沿用原面板设置 |
| 保留 `console`，显式设 `doh_token_auth: false` | 只接受基础路径，匿名查询不归属用户 | 沿用原面板设置 |

`doh_token_auth` 是仅用于纯 DNS 模式的顶层布尔字段。显式开启需要已有管理库。保留 `console` 后若数据库缺失、损坏或打不开，启动失败，请先检查挂载和备份。鉴权开启时，空白名单、停用或撤销的链接以及缺少 Token 的请求返回 403。纯 DNS 无需解密用户链接或加载管理证书。UDP、TCP、DoT、DoQ 均不校验用户凭证。**请用监听范围、代理和防火墙限制无鉴权入口，避免开放递归解析。**

## 可信代理与直连

DoH、DoH3 直连需要证书和密钥。使用 HTTP 回源时必须配置 `reverse_proxy`。下例可追加到全新部署示例的 `listeners` 列表，外部代理终止 HTTPS，并覆盖指定的两个请求头。

```yaml
      - protocol: http
        addr: 127.0.0.1:8080
        url_path: /dns-query
        get_user_ip_from_header: X-Real-IP
        reverse_proxy:
          trusted_proxies: ["127.0.0.1"]
```

即使关闭 Token 鉴权，也会校验直接回源的代理地址或 Unix 套接字权限、唯一的 `X-Forwarded-Proto: https` 和配置的客户端 IP 请求头。参阅[可信反向代理](console.md#proxy)和[Docker 私网回源](deployment.md#proxy-docker)。代理对外仍需限制访问。

没有配置 `console.public_url` 时，匿名 DoH 默认路径为 `/dns-query`，也可以按监听指定 `url_path`。使用面板的专属链接时，基础路径由 `console.public_url` 决定，必须保持与监听路径一致。切换模式后应核对代理转发的完整路径。

## 历史和升级

- 明细开启时继续采集查询明细、来源 IP 和上游请求。暂停明细后，这三类记录不再新增，汇总、用户最近使用时间和原有数据清理继续执行。重启后实时 QPS 重新计数。匿名 DoH 不计入用户或非 DoH 来源排行。
- 「查询日志」可输入 `=example.org` 精确匹配。新分段可按用户、服务或精确域名加时间定位。旧段、索引不完整的分段按时间扫描，域名关键词仍保留子串匹配。索引会增加写入量和空间占用。
- 两种模式都从 `<state_dir>/settings.yaml` 读取运行日志设置，默认记录 INFO、WARN、ERROR。可在面板编辑或手工修改后重启。设置仅影响运行历史，原始文件和 DNS 查询明细独立管理。
- 纯 DNS 模式不执行面板的归属地脚本或外查。复用管理库时仅做本地过期清理。独立启用的 `ipapi_tag` 插件仍可访问其配置的服务。
- 升级或回滚前请按[备份说明](deployment.md#备份升级与回滚)保存配置、管理库、密钥和运行目录，核对[插件迁移](plugin-state.md)及[归属地缓存](location-provider.md)。
