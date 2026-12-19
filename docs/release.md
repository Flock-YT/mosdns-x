# 维护者发布手册

[版本记录](../CHANGELOG.md) · [工作流运行记录](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml) · [发布页](https://github.com/Flock-YT/mosdns-x/releases)

## 约定

| 事件 | 检查与输出 |
| --- | --- |
| 推送分支、提交 PR | 前后端测试、静态资源一致性、容器与 Linux 发行包验证。无发布权限 |
| 推送 `v1.0.0-rc.1` 形式的标签 | 运行完整检查，发布同名镜像和 GitHub 预发布版，不占用 Latest |
| 推送 `v1.0.0` 形式的标签 | 运行完整检查，发布同名镜像和 GitHub 正式版 |
| 其他以 v 开头的标签 | 如版本格式错误、日志缺失或提交未进入 main，检查失败，不执行发布 |

版本采用 `v主版本.次版本.修订号`。破坏兼容性的变更递增主版本，兼容功能递增次版本，修复递增修订号。候选版本从 `-rc.1` 起递增。版本号不带前导零，候选序号必须是正整数。上游日期标签仅用于追溯，**不要批量推送本地所有标签**。

## 首次启用

- 确认 Actions 可用，仓库或组织允许工作流使用所列 Actions，并允许发布任务写入 Packages 和 Releases。工作流使用自动提供的 `GITHUB_TOKEN`。
- 建议在仓库规则中保护 `main`，要求 PR 通过 CI 的 `check`。对 `v*` 标签限制创建权限，禁止更新和删除。仓库设置需由维护者在 GitHub 单独启用。
- 确认 GHCR 同名包的写权限。首次发布后检查包的可见性，计划公开分发时用未登录环境实际拉取验证。
- 启用 GitHub 私密漏洞报告，见 [SECURITY.md](../SECURITY.md)。

## 每次发布

1. 平时将用户能感知的变化写入 `CHANGELOG.md` 的「未发布」。发版前移入一个新的二级标题，例如 `## v1.0.0-rc.1`，保留空的「未发布」。每个版本至少有一条以 `- ` 开头的变更。写明兼容性、配置、迁移与回滚风险。候选版转正式版时另写完整的正式版条目。
2. 核对 README、配置示例、截图、前端资源和许可证。按[贡献指南](../CONTRIBUTING.md)完成本地检查。先合并到 `main`，等目标提交的 CI 通过。
3. 在干净的工作区校验版本及日志。下面假设远程名为 `origin`，请按 `git remote -v` 的实际名称替换。本地试打包不会创建标签或访问发布接口。

```sh
version=v1.0.0-rc.1
remote=origin
git fetch "$remote" main
git status --short
git log -1 "$remote/main"
python3 release.py --version "$version" --check
python3 release.py --version "$version"
(cd "release/$version" && sha256sum -c SHA256SUMS)
```

macOS 可用 `shasum -a 256 -c SHA256SUMS`。每次试打包使用空目录，必要时传入 `--output "$(mktemp -d)"`。无版本参数时生成开发包。`-i 2` 仅构建 Linux amd64。`--skip-web` 仅适合刚运行过 `go generate ./web` 的工作区。

4. **以下步骤会公开发布。** 确认当前提交就是审核过的远程 `main` 提交，且版本尚未使用。只推送本次附注标签。

```sh
test -z "$(git status --porcelain)" &&
test "$(git rev-parse HEAD)" = "$(git rev-parse "$remote/main")" &&
git tag -a "$version" -m "mosdns-x $version" &&
git push "$remote" "refs/tags/$version"
```

5. 查看 Actions 的 `verify → image → publish`。验证任务用只读权限重新测试、构建 13 个 ZIP、生成 `SHA256SUMS` 和版本说明，并测试 Linux amd64 包的实际版本。镜像任务发布 Linux amd64 和 arm64 到 `ghcr.io/flock-yt/mosdns-x:<完整标签>`。发布任务重新校验附件，提取的日志正文和镜像命令一起进入 Release。镜像不设置浮动标签。
6. 验收发布页，核对预发布标记、13 个包和校验清单。下载一个包校验并运行 `mosdns version`。核对镜像标签、架构与可见性，按[部署验收](deployment.md#remote)确认登录和缺少凭证时的拒绝行为。

## 失败与回退

- 检查失败时镜像和 Release 均不会发布。临时服务故障可在原运行记录中重跑失败任务。源码、工作流或日志需要修改时，提交修复并使用新版本号。
- 镜像和 GitHub Release 分两步发布。镜像已发布但 Release 失败时，先检查是否已有同名草稿或公开版本。确认没有公开版本和冲突草稿后，在构建附件有效期内仅重跑失败的发布任务。附件保留 5 天。不要覆盖已有的公开文件。
- 已发布版本有问题时，标注受影响版本和临时回退办法，按[回滚步骤](deployment.md#备份升级与回滚)恢复上一版本并发布修正版。保留原标签和校验清单。
