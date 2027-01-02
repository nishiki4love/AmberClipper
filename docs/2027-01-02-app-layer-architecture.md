# 根目录架构收敛与 `internal/app` 领域分层

日期：2027-01-02
分支：`refactor/app-architecture`（基于 `feat/v0.1.0-init` 独立工作树）

## 本轮目标

在不改动任何业务逻辑、并发语义与测试断言的前提下，消除项目根目录的 27 个 `.go` 文件堆积问题，去掉 `app_batch1~4` 等开发批次痕迹，将顶层应用编排层收拢为职责清晰的 `internal/app` 包。

## 完成事项

### 1. 根目录极简化

重构前，根目录平铺了 3,500 余行 `main.go` 以及 26 个 `app_*.go`、`perf_probe.go`、`locale_env_test.go` 文件。重构后，根目录仅保留 10 行入口文件 [main.go](../main.go)，只负责调用 `app.Run()`。

### 2. 五层架构清晰落地

```text
入口层:     main (根目录 main.go)
应用编排层: internal/app (协调生命周期、跨模块流程与线程切换)
表现层:     internal/ui、internal/window、internal/theme
领域引擎层: internal/domain 及 capture、clip、ocr、pin、privacy、settings、smartrule、syncengine、textlab、update、vault、migration
基础设施层: internal/storage 与 modules/* (macOS Swift 原生模块)
```

### 3. `internal/app` 领域划分矩阵

通过 Go AST 工具无损切分全部 367 个顶层声明（0 遗漏、0 重复），并补齐包级文档 [doc.go](../internal/app/doc.go)：

| 维度 | 文件 | 核心职责 |
|---|---|---|
| 核心与生命周期 | `doc.go`、`run.go`、`app.go`、`lifecycle.go`、`actions.go`、`window_adapter.go` | 包文档、启动入口与单实例锁、`amberApp` 装配、运行时启停、UI 回调组装、MyGo 窗口适配器 |
| 截图与媒体 | `capture.go`、`scroll_capture.go`、`editor.go`、`viewer_collage.go` | 区域/延时/重复截图、滚动长截图、二次标注与乐观并发编辑、独立看图窗与多图拼图 |
| 贴图与识别 | `pin.go`、`ocr.go` | 桌面贴图与穿透联动、离线 Vision OCR 与增强模型下载切换 |
| 剪贴板工作流 | `manage.go`、`trash.go`、`queue.go`、`textlab.go` | 分组/极速列表/热键/更新、24 小时回收站、顺序粘贴队列、文本工坊与动态模板 |
| 隐私与智能规则 | `security_rules.go`、`vault.go` | 会议录屏保护、智能分组规则映射与回溯、私密分组加解密与跨分组迁移 |
| 迁移与加密同步 | `library_migration.go`、`sync.go`、`sync_secrets.go` | 资料库定位与冻结迁移、端到端加密同步、WebDAV 钥匙串服务器归属绑定 |
| 国际化与消息 | `i18n.go`、`messages.go` | 语言切换与视图外动态文案、错误原因本地化映射 |
| 性能探针 | `perf_probe.go` | 仅在 `perf` 标签下编入的真实窗口性能探针 |

### 4. 配套引用与测试迁移

- 14 个测试文件以 `git mv` 迁入 `internal/app/` 并按领域重命名（如 `capture_viewer_test.go`、`workflows_test.go`、`security_vault_test.go`、`sync_migration_test.go`）。
- 修正 `internal/app/i18n_test.go` 与 `internal/app/sync_migration_test.go` 中指向 `mygo.json` 与 `resources/` 的相对路径。
- 同步更新 `e2e/desktop_test.go` 的 Go `-overlay` 路径键、`e2e/testdata/desktop_app.go` 的包名声明，以及 `internal/i18ntest/source_scan_test.go` 中的白名单文件路径。
- 完整保留 `window_adapter.go` 的 `_ "image/gif"`、`_ "image/jpeg"` 与 `i18n.go` 的 `_ "github.com/egoist/mygo/locales/zh-Hant"` 空白导入。

## 验证结果

- `gofmt -l .`：输出为空，所有 Go 文件格式规范。
- `go tool mygo vet`：零错误、零告警。
- `go test -count=1 ./internal/...`：全部包通过（含 `internal/app`、`internal/i18ntest`、`internal/appinfo` 及 20 个领域与基础设施包）。
- `internal/app/instance_test.go`：`TestLockComesBeforeLibrary` 已同步改为校验 `run.go` 中的 `Run()` 并复跑通过。
- 三种构建目标均通过：标准构建、`-tags "perf mygo_noinspector"` 性能探针构建、`-tags desktop_e2e -overlay ...` E2E 构建。
- 根目录仅剩 `main.go`（10 行）。
- 注：新工作树未预编译 Swift 原生模块，因此本次未执行 `modules/macbridge` 与 `modules/maccapture` 的原生宿主测试，也未改动主工作区中的任何文件。

## 后续待办

- 待用户确认并合入主分支后，可视情况进一步评估将 `internal/app` 内的 `amberApp` 内部大结构体按子系统做二级结构收敛。
