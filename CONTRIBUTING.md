# 参与 mosdns-x 的开发

请先查看[已有问题](https://github.com/Flock-YT/mosdns-x/issues)。功能建议请说明使用场景，缺陷报告请提供版本、平台、脱敏后的最小配置、复现步骤、期望与实际结果。疑似漏洞请按[安全反馈流程](SECURITY.md)处理。

## 本地开发

使用 `go.mod` 指定的 Go 工具链。Go 模块路径沿用上游，仓库、发行包和问题跟踪入口使用 Flock-YT。编译现有前端只需要 Go。修改前端需 Node.js 24 和 npm，发布工具使用 Python 3.9 或更高版本的标准库。

```sh
go build -o mosdns .
go generate ./web
npm test --prefix web
npm run preview:offline --prefix web
go test ./...
go vet ./...
go test -race ./coremain ./pkg/console ./pkg/dnsstats ./pkg/reverseproxy ./pkg/server ./pkg/server/http_handler
python3 -m unittest discover -s scripts
```

- `go generate ./web` 执行 `npm ci`、类型检查、Vite 构建与压缩。前端变更需要一起提交 `web/static`。不要手工编辑压缩文件。
- 浏览器打开 `release/preview.html` 即可查看离线模拟数据。更新截图时安装 Chrome 或 Chromium，执行 `python3 scripts/screenshots.py`。非标准路径可设置 `CHROME`。脚本使用临时浏览器配置，仅渲染离线页面。提交前确认中文字体、图表和底部内容完整。
- 容器验证需要 Docker、Compose、OpenSSL、curl 和 Python 3。在空闲的本机端口 19090、18443 上运行下列检查。脚本使用独立临时目录和一次性密码，退出时清理测试容器。

```sh
docker compose config -q
docker build -t mosdns-x:local-check .
bash scripts/test-compose.sh
```

## 提交 PR

从 `main` 建立主题分支。请尽量让一次 PR 只解决一个问题，说明行为和兼容性变化，添加相应的回归测试。涉及界面时附模拟数据截图，涉及配置时更新示例和升级说明。用户可感知的变化写入 [CHANGELOG.md](CHANGELOG.md) 的「未发布」部分。

不要提交 `runtime/`、私钥、管理密码、用户专属链接、真实日志或数据库。版本号与发行标签由维护者按[发布手册](docs/release.md)管理。
