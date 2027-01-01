---
name: amberclipper-release
description: 规划、准备和排查 AmberClipper 的 GitHub 发版。适用于判断发版 PR、选择版本号、运行准备发版工作流、验收安装包和检查草稿 Release。日常功能和修复 PR 合并时无需调用。
---

# AmberClipper 发版

## 判断是否发版

- 功能和修复先通过各自的 PR 合入 `main`。需要交付用户可感知的改动时，从最新 `main` 单独准备发版。
- 发版 PR 的源分支必须来自本仓库，分支名为 `release/vX.Y.Z`，目标为 `main`。PR 必须更新 `CHANGELOG.md`，`mygo.json` 只允许修改 `version`。项目代码、应用标识或构建配置的调整先走日常 PR。
- 自动版本规则以 `scripts/prepare-release.sh` 为准。首次发版沿用 `mygo.json` 的版本。此后有 `feat` 升次版本，常规修复升补丁版本，不兼容变更在 `0.x` 阶段升次版本，进入 `1.x` 后升主版本。需要时可显式指定版本号。

## 准备并核对 PR

1. 核对远端 `main` 已包含应用和工作流，检查最新正式标签、待发改动以及是否已有发版 PR 或草稿。
2. 用户要求准备发版时，在 GitHub Actions 运行 `准备发版`，分支选 `main`。命令行可用 `gh workflow run prepare-release.yml --ref main`，指定版本时附加 `-f version=X.Y.Z`。
3. 核对生成的 PR 范围和更新日志。更新日志从提交记录提取，合并前确认覆盖本次交付内容。若工作流已推送分支但创建 PR 失败，从运行摘要打开比较链接，并检查仓库的 Actions 创建 PR 权限。

## 合并和验收

1. 维护者合并发版 PR 后，`合并后发版` 检查分支和文件范围，在该合并提交上编译 Swift 原生模块、运行测试并构建 macOS Apple Silicon 的 DMG。若合并时带进其他更新，按运行提示核对草稿的更新日志。
2. 签名和公证配置齐全时，工作流创建草稿 Release。没有签名凭据时，在 Actions 的 Artifacts 获取测试包。配置项和应用标识校验见 `.github/workflows/release-on-merge.yml`，核对配置时只查看 Secret 名称。
3. 对照合并提交、版本和更新日志验收草稿里的安装包。取得公开发布授权后，再使用 GitHub 的 `Publish release` 公开草稿中的同一份安装包。
4. 遇到可恢复的构建失败时，在原运行上重跑以保留合并提交。补齐签名凭据后选择重跑全部任务。已经上传到同一提交草稿的安装包会保留，正式 Release 不可由工作流覆盖。

准备 PR、合并 PR 和公开 Release 各按用户授权执行。仅咨询发版规则或检查状态时，使用只读操作。
