# 维护者发布手册

[版本记录](../CHANGELOG.md) · [工作流运行记录](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml) · [发布页](https://github.com/Flock-YT/mosdns-x/releases)

## 约定

| 事件 | 检查与输出 |
| --- | --- |
| 推送分支、提交 PR | 前后端测试、静态资源一致性、容器与 Linux 发行包验证。无发布权限 |
| 推送 `v1.0.0-rc.1` 形式的标签 | 检查通过后先创建 GitHub 预发布版，再发布两份同名镜像，跳过 `latest` |
| 推送 `v1.0.0` 形式的标签 | 检查通过后先创建 GitHub 正式版，再发布同名镜像。只有最高正式版更新两端的 `latest` |
| 其他以 v 开头的标签 | 如版本格式错误、日志缺失或提交未进入 main，检查失败，不执行发布 |

版本采用 `v主版本.次版本.修订号`。破坏兼容性的变更递增主版本，兼容功能递增次版本，修复递增修订号。候选版本从 `-rc.1` 起递增。版本号不带前导零，候选序号必须是正整数。上游日期标签仅用于追溯，**不要批量推送本地所有标签**。

## 首次启用

1. 在 Docker Hub 创建公开仓库 [flockyt/mosdns-x](https://hub.docker.com/r/flockyt/mosdns-x)。在 [Docker 账号设置](https://app.docker.com/settings/personal-access-tokens) 中生成独立的、有期限的 Repo Read & Write 令牌，关闭删除和云沙箱权限。个人令牌作用于该账号管理的仓库，不能限制到单个镜像。
2. 在 GitHub 仓库的 Settings → Secrets and variables → Actions 中，将仓库变量 `DOCKERHUB_USERNAME` 设为 `flockyt`，将令牌保存为仓库密钥 `DOCKERHUB_TOKEN`。到期前创建新令牌，替换密钥，验证新令牌可用后撤销旧令牌。切勿把令牌写入源码、日志或工单。
3. 确认以下 GitHub 设置。

- 确认 Actions 可用，仓库或组织允许工作流使用所列 Actions，并允许发布任务写入 Packages 和 Releases。GHCR 使用自动提供的 `GITHUB_TOKEN`。仅镜像任务登录 Docker Hub。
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

5. 查看 Actions 的 `verify → publish → image`。验证任务以只读权限测试、构建 13 个 ZIP、生成 `SHA256SUMS` 和版本说明。发布任务重新校验附件，创建 GitHub Release 并给出两个仓库的下载命令。镜像任务构建 Linux amd64 和 arm64 镜像并推送到 GHCR，按摘要复制完整镜像索引到 Docker Hub。发布任务串行运行，防止不同版本同时修改 `latest`。
6. 检查预发布标记、13 个包和校验清单。下载一个包校验并运行 `mosdns version`。确认两个仓库的镜像索引摘要一致，在未登录环境拉取并检查版本，再按[部署验收](deployment.md#remote)验证服务。

```sh
for image in flockyt/mosdns-x ghcr.io/flock-yt/mosdns-x; do
  docker buildx imagetools inspect "$image:$version"
  docker pull "$image:$version"
  docker run --rm "$image:$version" version
done
```

## 首次同步和补发

在 [Release mosdns-x](https://github.com/Flock-YT/mosdns-x/actions/workflows/release.yml) 选择 Run workflow，分支选 `main`，输入完整版本号。也可执行以下命令。

```sh
gh workflow run release.yml --ref main -f version=v1.0.0-rc.1
```

手动同步仅处理已有的公开 Release 和 GHCR 镜像，检查两种架构的源码提交与 Git 标签相符。它不会重新构建、推送 Git 标签或修改 Release。Docker Hub 同名镜像已存在时，摘要相同则跳过，冲突则停止。只有最高正式版可以补齐两端的 `latest`。

## 失败与回退

- 验证失败时不会发布。若创建 Release 失败，先检查同名草稿和已发布版本。确认没有冲突后，在验证附件的 5 天保留期内重跑失败任务。不要覆盖已发布文件。
- Release 已发布但镜像失败时，修复权限或网络后在原运行记录中只重跑失败任务。若 GHCR 已有同版本镜像，也可从 `main` 手动同步。镜像任务失败期间，Release 仍可下载，两个仓库可能暂时不同步。
- 源码或发布内容需要修正时，保留旧标签和校验清单，提交修复并发布新版本。标注受影响版本和临时回退办法，按[回滚步骤](deployment.md#备份升级与回滚)恢复上一版本。
