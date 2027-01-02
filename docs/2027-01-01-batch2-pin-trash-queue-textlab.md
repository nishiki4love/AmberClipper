# 2027-01-01 · 批次 2（P1）贴图进阶、24 小时回收站、顺序粘贴队列与本地文本工坊落地

## 本轮目标

在批次 1 截图进阶与独立看图闭环之上，完成 **AmberClipper** 批次 2（P1 效率增强第二阶段）全部 4 大核心模块（桌面贴图进阶、24 小时轻量回收站、顺序粘贴队列与悬浮胶囊、本地文本工坊与动态模板）从 SQLite `v2` 版本化迁移、纯 Go 领域引擎、Swift 原生按键模拟、无边框毛玻璃原生 UI 视图到 `main.go` 主链路的全量落地，并通过独立质量验收（含首轮 3 项端到端交互入口缺口整改复验）、三大 Swift 原生模块检查、MyGo 静态检查与全仓库 17/17 包 `-race` 回归测试。

## 完成事项

### 1. 交付范围与全仓库模块清点

| 包路径 | 变更类型 | 核心交付摘要 | 关键新增与扩展符号 |
|---|---|---|---|
| `modules/macbridge` | 扩展 | Swift 原生新增单按键模拟能力（静默检查辅助功能权限，支持 `tab`、`return`/`enter`、`escape`、`space`，无权限返回 `ErrAccessibilityDenied`）及 `FakeBridge` 按键记录替身 | `Bridge.SimulateKey`、`FakeBridge.SimulatedKeys` |
| `internal/domain` & `internal/settings` | 扩展 | 新增 24 小时回收站保留时长配置（默认 24h，范围 1..168h）、顺序粘贴队列枚举与配置模型、回收站查询过滤字段与队列持久化仓储契约 | `ErrQueueEmpty`、`PasteQueueOrder`、`PasteQueueSuffixKey`、`PasteQueueStatus`、`QueueSplitDelimiter`、`PasteQueueItem`、`PasteQueueSettings`、`QueueSnapshot`、`PasteQueueRepository`、`ClipRepository.CountTrash` |
| `internal/storage` | 扩展 | 落地 SQLite `v2` 迁移（`p1_trash_and_paste_queue`：回收站索引 `idx_clip_items_trash`、`paste_queue_items` 表与出队索引）；新增跨版本升级前自动 `VACUUM INTO` 快照备份与保留最新 3 份裁剪；实现 `Search(OnlyDeleted)`、`CountTrash` 与完整 `PasteQueueRepository` | `RunMigrationsWithBackup`、`Store.Queue`、`PasteQueueRepository` |
| `internal/privacy` | 扩展 | 落地 24 小时回收站低频后台物理清理调度器（启动补扫 + 默认 15 分钟周期扫描，动态读取最新保留时长，物理清理到期软删记录并联动清理孤立媒体文件） | `TrashScheduler`、`TrashSchedulerOptions` |
| `internal/textlab` | 新增 | 全新纯 Go 本地文本工坊与模板求值包（零新增外部第三方依赖，复用 `go.mod` 既有 `golang.org/x/text` 与 `github.com/google/uuid`），完整覆盖清洗排版、大小写命名、开发格式编解码、行处理与信息提取四大类 62 项内置变换、零宽字符检测与一键清洗、正则查找替换及动态模板解析求值（`date`、`datetime`、`uuid`、`clipboard`、`input:字段|默认`、同名联动与 JSX 抗误判） | `AllTransforms`、`ApplyTransform`、`DetectZeroWidth`、`StripZeroWidth`、`ComputeTextStats`、`RegexReplace`、`ParseTemplate`、`RenderTemplate` |
| `internal/syntax` | 新增 | 全新纯 Go 轻量多语言词法高亮引擎（覆盖 Go、JS/TS、Python、SQL、JSON、Shell、Rust、HTML/CSS），输出按语义 Token 着色且适配四套毛玻璃主题的词法片段 | `TokenKind`、`HighlightLines`、`DetectLanguage` |
| `internal/clip` | 扩展 | 落地顺序粘贴队列领域服务 `QueueService`（单条/多选/拆分/自动入队且强制跳过敏感凭证、FIFO/LIFO、出队直贴后附加 `Tab`/`↵` 且无 AX 权限平滑降级为仅复制、撤销出队、全部合并粘贴、重排、单条移除、暂停继续、清空与锁外快照订阅广播）；`Monitor` 补充 `OnItemCaptured` 钩子 | `QueueService`、`QueueServiceOptions`、`MonitorOptions.OnItemCaptured` |
| `internal/pin` | 扩展 | 深化桌面悬浮贴图能力：图片贴图按需隐形本地 OCR 划词层（按图哈希缓存且 `UpdatePinImage` 后立即失效）及复制回调；鼠标穿透对照半透明模式（记忆透明度、`SetInputRegion` 左上角 `28×28` 恢复点、贴图窗内 `P` 键与全局解绑）；文本/代码/色值桌面便利贴语法高亮与划词复制 | `Options.OCRService`、`Options.OnCopyText`、`Manager.ToggleAllClickThrough`、`PinWindow.SetInputRegion` |
| `internal/window` | 扩展 | 新增边缘悬浮顺序粘贴队列胶囊窗口控制器（支持收起态 `320×44` 与展开态 `336×400` 贴边定位与防截屏同步）、全局快捷键 `ActionPinToggleClickThrough`（默认 `⌘⌥⇧P`）及独立文本工坊毛玻璃窗口构造器 | `QueueCapsuleController`、`ActionPinToggleClickThrough`、`NewTextWorkshopWindowOptions` |
| `internal/ui` | 扩展 | 落地 24 小时回收站浏览视图（倒计时、恢复、彻底删除、清空二次确认）、边缘悬浮顺序粘贴队列胶囊（收起/展开态「粘贴下一项」、FIFO/LIFO、无/Tab/↵ 附加键、自动入队开关、`ui.List.Reorder` 拖拽重排、撤销、合并粘贴与清空）、`⌘T` 双栏无边框毛玻璃文本工坊（四大类 62 项变换、独立正则查找替换栏、低饱和前后对比、写回原卡片、换行/逗号/Tab 拆分入队、零宽一键清洗条）、动态模板填参实时预览弹窗，以及卡片零宽提示与空格速览统一「贴到桌面」动作 | `QueueCapsuleView`、`TextWorkshopView`、`TemplateModalOverlay`、`TrashView`、`PanelState.QueueCount` |
| `main.go` & `app_batch2.go` | 扩展 | 全量接通贴图 OCR 划词与全局解绑热键、24 小时回收站调度与动作、顺序粘贴队列与悬浮胶囊（真实桌面运行延迟至 `startRuntime` 主循环就绪后初始化控制器避免启动前主线程阻塞，测试环境自动挂接零阻塞 `fallbackTestScreenProvider`）、`⌘T` 文本工坊写回同步 FTS5、卡片零宽一键清洗及动态模板粘贴拦截求值；补齐 [app_batch2_test.go](../app_batch2_test.go) 4 项端到端集成测试 | `initQueueCapsule`、`ensureQueueCapsuleController`、`handlePasteNextQueue`、`openTextWorkshop`、`handleStripZeroWidth`、`handleTemplatePasteIntercept` |

### 2. 独立质量验收闭环整改记录

首轮独立验收（Verifier）在命令门禁、Migration v2、回收站与 `textlab` 全部通过的前提下，通过端到端交互可达性深查定位并闭环修复了以下 3 处功能入口缺口：

1. **顺序粘贴队列悬浮胶囊补齐「粘贴下一项」出队闭环**：在 [internal/ui/queue_capsule.go](../internal/ui/queue_capsule.go) 新增 `QueueCapsuleActions.OnPasteNext` 与 `QueueCapsuleState.TriggerPasteNext()`，在收起态窄胶囊和展开态底栏均提供无边框「粘贴下一项」主按钮（空队或暂停态自动禁用）；在 [app_batch2.go](../app_batch2.go) 绑定 `handlePasteNextQueue`，并在 [app_batch2_test.go](../app_batch2_test.go) 验证胶囊触发出队直贴与附加 `tab` 按键。
2. **文本工坊「拆分入队」补齐分隔符微切换**：在 [internal/ui/text_workshop.go](../internal/ui/text_workshop.go) 底栏「拆分入队」旁新增紧凑无边框分隔符选择微条（`换行` / `逗号` / `Tab`，写入 `SplitDelimiter` 为 `newline` / `comma` / `tab`），点击时按所选分隔符回调 `OnSplitToQueue`，并在 UI 单测补齐切换逗号与 Tab 拆分断言。
3. **非图片卡片「贴到桌面」入口与贴图单窗 `P` 键切换穿透**：在 [internal/ui/quicklook.go](../internal/ui/quicklook.go) 空格速览顶栏为全部非敏感凭证记录补充无边框「贴到桌面」入口（敏感凭证继续屏蔽）；在 [internal/pin/view.go](../internal/pin/view.go) 窗口快捷键与 `OnKey` 补齐无修饰 `P` 键切换鼠标穿透对照模式，并通过 `pin_p1_test.go` 零响应式泄漏验证。

## 验证结果

全部门禁检查经独立质量验收复测一次通过，零新增外部第三方依赖（`git diff go.mod` 为空）：

| 检查项 | 执行命令 | 实测结果 |
|---|---|---|
| 代码格式检查 | `gofmt -l .` | 无输出（全仓库格式合规） |
| 原生模块检查 | `go tool mygo native check modules/macbridge && go tool mygo native check modules/maccapture && go tool mygo native check modules/macvision` | 三大 macOS Swift 原生模块全部通过 |
| 静态分析与 MyGo 规则检查 | `go tool mygo vet` | 零告警通过 |
| 全仓库竞态与集成测试 | `go test -v -race -count=1 ./...` | **17/17 包全绿 PASS**（含根包 14 项端到端集成测试、`internal/textlab`、`internal/syntax`、`internal/ui`、`internal/pin` 全部视图零 `Untracked` / `StaticEffects` / `OwnedWrites` 断言） |
| 视觉与文案规范审查 | 无边框毛玻璃四套主题核查 + 99 个改动/新增文件禁用符号与句式扫描 | 零 `1px` 硬边框与实线分割线，统一中点 `·` 元信息分隔，英文长破折号与禁用句式均为 0 处 |

## 后续待办（批次 3 推进计划）

1. **智能分组规则引擎与私密加密分组（F-11 / F-12）**：落地 SQLite `v3` 迁移（智能分组规则 JSON 与加密分组盐值/Argon2id 参数/验证标签/恢复密钥哈希），新建 `internal/smartrule` 规则引擎（来源 App、内容类型、正则/关键词多条件 `AND/OR` 匹配与虚拟分组检索）与 `internal/vault`（Argon2id + AES-256-GCM 本地加密、零明文落盘与 FTS5 彻底隔离、内存密钥自动清零、空闲自动锁定、Touch ID 解锁与一次性恢复密钥）。
2. **增强本地 OCR（方案 A：ONNX Runtime + PP-OCRv5 按需模型管理）**：落地离线模型下载校验、管理界面及可切换的 `macOS Vision` / `PP-OCRv5` 识别后端。
