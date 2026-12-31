# 维护者发布手册

[版本记录](../CHANGELOG.md) · [工作流运行记录](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml) · [发布页](https://github.com/Flock-YT/mosdns-x/releases)

## 版本规则

Flock-YT 维护版自 v1.2.7 之后使用 CalVer。版本号表明发布时间，兼容性请看每版说明。旧版标签、镜像和上游基线保留，不参与新版本计数。

| 类型 | 北京时间 2026 年 12 月 31 日的示例 | GitHub 和镜像 |
| --- | --- | --- |
| stable | `v2026.12.31`、`v2026.12.31.2`、`v2026.12.31.3` | 正式版，最高正式版更新 `latest` |
| alpha | `v2026.12.31-alpha.1` | 预发布，仅发布同名镜像 |
| beta | `v2026.12.31-beta.1` | 预发布，仅发布同名镜像 |
| rc | `v2026.12.31-rc.1` | 预发布，仅发布同名镜像 |

- 按 `Asia/Shanghai` 的日历日期计算，月份和日期补齐两位。次日从 `v2027.01.01` 重新开始。
- 每个类型每天独立取已有标签的最大序号加一，按数字比较。正式版首个标签省略序号，禁止 `.1`、`.0`、`.02`。失败后已创建的标签仍占号，不移动或复用。
- Git 标签、Release、镜像和 `mosdns version` 显示同一版本，内部变量去掉开头的 `v`。ZIP 沿用固定平台名，便于原有下载脚本继续使用。
- 在 `CHANGELOG.md` 的 `## 未发布` 下至少写一条以 `- ` 开头的变更。破坏性变更请在开头标出，说明配置迁移、数据备份和回滚办法。每次预发布也会归档日志，转正式版时请补齐完整说明。
- 分支和 PR 只运行 CI。推送 `v*` 标签会触发发布检查，不要批量推送上游标签。

## 首次启用

1. 在 Docker Hub 创建公开仓库 [flockyt/mosdns-x](https://hub.docker.com/r/flockyt/mosdns-x)。在 [Docker 账号设置](https://app.docker.com/settings/personal-access-tokens) 中生成独立的、有期限的 Repo Read & Write 令牌，关闭删除和云沙箱权限。个人令牌作用于该账号管理的仓库，不能限制到单个镜像。
2. 在 GitHub 仓库的 Settings → Secrets and variables → Actions 中，将仓库变量 `DOCKERHUB_USERNAME` 设为 `flockyt`，将令牌保存为仓库密钥 `DOCKERHUB_TOKEN`。到期前创建新令牌，替换密钥，验证新令牌可用后撤销旧令牌。切勿把令牌写入源码、日志或工单。
3. 确认以下 GitHub 设置。

- 确认 Actions 可用，仓库或组织允许工作流使用所列 Actions，并允许发布任务写入 Packages 和 Releases。GHCR 使用自动提供的 `GITHUB_TOKEN`。仅镜像任务登录 Docker Hub。
- 建议在仓库规则中保护 `main`，要求 PR 通过 CI 的 `check`。对 `v*` 标签限制创建权限，禁止更新和删除。仓库设置需由维护者在 GitHub 单独启用。
- 确认 GHCR 同名包的写权限。首次发布后检查包的可见性，计划公开分发时用未登录环境实际拉取验证。
- 启用 GitHub 私密漏洞报告，见 [SECURITY.md](../SECURITY.md)。

## 从 Actions 自动发布

1. 核对更新日志、README、配置示例、截图与许可证，按[贡献指南](../CONTRIBUTING.md)完成检查。将变更合并到 `main`，等待 CI 通过。
2. 打开 [Release mosdns-x](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml)，选择 **Run workflow** 和 `main`。选择 `stable`、`alpha`、`beta` 或 `rc`，留空 `version`。默认的 `sync` 只补同步，不创建版本。
3. **运行会公开发布。** 工作流按远程标签自动编号，先在临时工作区归档「未发布」并测试、打包。验证通过后重新检查日期、序号和分支，向 `main` 原子推送仅包含更新日志的提交及附注标签，再创建 Release 和镜像。验证期间跨日、分支前移或标签冲突时停止，重新核对最新的 `main` 后再运行。

自动模式需要 Actions 有权更新 `main` 并创建 `v*` 标签。如果仓库要求全部变更走 PR，请保留保护规则，使用下方手动流程。两种流程都串行执行，已发布的版本不覆盖。

## 本地预演与手动标签发布

在干净的工作区刷新标签，按需把 `stable` 换成预发布类型。只预览编号时，运行到 `echo` 即可。以下命令中的 `origin` 请替换为实际远程名。

```sh
remote=origin
git fetch "$remote" main --tags
version=$(python3 release_version.py --next stable)
echo "$version"
python3 release_version.py --prepare "$version"
python3 release.py --version "$version" --check
python3 release.py --version "$version"
(cd "release/$version" && sha256sum -c SHA256SUMS)
```

`--prepare` 仅修改本地 `CHANGELOG.md`，把「未发布」移入刚生成的版本标题。试打包不创建标签或发布。macOS 可用 `shasum -a 256 -c SHA256SUMS`。用 `-i 2` 只构建 Linux amd64。重复试打包请用空的 `--output` 目录。

提交更新日志并通过 PR 合并到 `main`。切到审核通过的最新主分支提交，在同一北京时间日期内再次确认版本号。**推送以下标签会公开发布。**

```sh
git fetch "$remote" main --tags
test -z "$(git status --porcelain)" &&
test "$(git rev-parse HEAD)" = "$(git rev-parse "$remote/main")" &&
test "$version" = "$(python3 release_version.py --next stable)" &&
python3 release.py --version "$version" --check &&
git tag -a "$version" -m "mosdns-x $version" &&
git push "$remote" "refs/tags/$version"
```

预发布请将两处 `stable` 换成同一类型。标签必须是当天该类型的下一个版本，提交必须属于 `main` 历史，日志中必须有且仅有一个匹配标题。校验失败不会创建 Release 或推送镜像。

## 验收

查看 Actions 的 `plan → verify → record → publish → image`。确认预发布标记、13 个 ZIP 和 `SHA256SUMS`，下载一个包校验并运行 `mosdns version`。镜像任务构建 Linux amd64 和 arm64 两种架构，按摘要从 GHCR 复制到 Docker Hub。确认两个仓库的镜像索引摘要一致，在未登录环境拉取并检查版本，再按[部署验收](deployment.md#remote)验证服务。

```sh
for image in flockyt/mosdns-x ghcr.io/flock-yt/mosdns-x; do
  docker buildx imagetools inspect "$image:$version"
  docker pull "$image:$version"
  docker run --rm "$image:$version" version
done
```

## 首次同步和补发

在 [Release mosdns-x](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml) 选择 Run workflow，分支选 `main`，类型选 `sync`，在 `version` 输入完整版本号。也可执行以下命令。

```sh
gh workflow run release.yml --ref main -f channel=sync -f version=v1.2.7
```

手动同步仅处理已有的公开 Release 和 GHCR 镜像，检查两种架构的源码提交与 Git 标签相符。它不会重新构建、推送 Git 标签或修改 Release。Docker Hub 同名镜像已存在时，摘要相同则跳过，冲突则停止。只有最高正式版可以补齐两端的 `latest`。

## 失败与回退

- 验证失败时不会发布。如果日志和标签已经推送，只重跑失败任务，以免重复编号。若创建 Release 失败，先检查同名草稿和已发布版本。确认没有冲突后，在验证附件的 5 天保留期内重跑失败任务。不要覆盖已发布文件。
- Release 已发布但镜像失败时，修复权限或网络后在原运行记录中只重跑失败任务。若 GHCR 已有同版本镜像，也可从 `main` 手动同步。镜像任务失败期间，Release 仍可下载，两个仓库可能暂时不同步。
- 源码或发布内容需要修正时，保留旧标签和校验清单，提交修复并发布新版本。标注受影响版本和临时回退办法，按[回滚步骤](deployment.md#备份升级与回滚)恢复上一版本。
