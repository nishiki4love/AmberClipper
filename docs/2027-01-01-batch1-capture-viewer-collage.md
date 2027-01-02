# 2027-01-01 · 批次 1（P1）截图进阶、独立看图窗与多选拼图落地

## 本轮目标

在现有 Iteration 1 + Iteration 2 核心 P0 闭环基础上，完成 **AmberClipper** 批次 1（P1 效率增强第一阶段）全部 6 项核心能力从 macOS Swift 原生模块、纯 Go 领域与图像处理引擎、无边框毛玻璃原生 UI 视图到 `main.go` 应用主链路的全量落地，并通过独立质量验收（含首轮 5 项缺陷整改复验）、三大 Swift 原生模块校验、MyGo 静态检查与全仓库 `-race` 回归测试。

## 完成事项

### 1. 交付范围与全仓库模块清点

| 包路径 | 变更类型 | 核心交付摘要 | 关键新增与扩展符号 |
|---|---|---|---|
| `modules/macbridge` | 扩展 | Swift 原生补齐 `.pixel` 单位滚轮事件模拟（静默前置 `AXIsProcessTrusted()`，未授权返回 `ErrAccessibilityDenied`）与 `FakeBridge` 滚轮回调替身 | `Bridge.SimulateScrollWheel`、`FakeBridge.SetOnScrollWheel` |
| `modules/maccapture` | 扩展 | Swift 原生新增句柄式区域高频抓帧器（会话期缓存排除本进程窗口的 `SCContentFilter` 与局部 `sourceRect`，macOS 14+ 走 `SCScreenshotManager`，macOS 13 走 `SCStream` 回退）及独立窗口透明阴影捕获（保留原生圆角与 Alpha 软阴影）；`FakeCapturer` 补充虚拟长图画布与透明阴影窗口合成 | `OpenRegionGrabber`、`RegionGrabber`、`CaptureWindowImage`、`CapturedWindow`、`ErrWindowNotFound`、`ErrWindowCaptureFallback` |
| `internal/domain` & `internal/settings` | 扩展 | 向后兼容扩展窗口透明阴影默认开关、本地截图美化配置（4 预设、留白、圆角、投影）与多选拼图偏好（模式、间距、外边距、对齐、底色），补齐滚动状态机与拼图领域模型及边界归一化 | `WindowCaptureMode`、`ScrollCaptureState`、`BeautifySettings`、`CollageSettings`、`ScrollCaptureOptions`、`CollageRequest`、`SetBeautifySettings`、`SetCollageSettings`、`SetDefaultWindowShadowCapture` |
| `internal/privacy` | 扩展 | 在完全不改变既有 6 类高危凭证 90 秒自动销毁规则的前提下，新增面向画布一键敏感打码的手机号与邮箱合并去重检测，返回精确非重叠字节偏移区间 | `SecretKindPhone`、`SecretKindEmail`、`RedactionOptions`、`DefaultRedactionOptions`、`DetectRedactionTargets` |
| `internal/theme` | 扩展 | 新增 4 套本地截图美化预设元数据（`warm_amber`、`ice_mist`、`smoked_slate`、`pure_paper`）及低饱和语义色（`DiffAddBg`、`DiffDelBg`、`SelectionRingBg`），纳入四套主题 WCAG AA `>= 4.5:1` 门禁 | `BeautifyPreset`、`AllBeautifyPresets`、`ResolveBeautifyPreset` |
| `internal/capture` | 扩展 | 落地 F-03 滚动长截图粘性头尾排除与两阶段重叠垂直拼接引擎、窗口透明阴影捕获与受限回退、画布本地一键敏感打码（单条撤销快照 + 独立可编辑矢量块）、4 预设本地美化渲染管线、纯 Go 无损旋转/翻转及多选图片一键拼图（纵/横/宫格，`16,384 px` 防 OOM 上限与自动入史） | `ScrollStitcher`、`ScrollSession`、`CaptureWindowWithShadow`、`AutoRedactSession`、`AddAnnotationsBatch`、`ApplyBeautify`、`Rotate90CW/CCW`、`FlipHorizontal/Vertical`、`BuildCollageImage`、`StitchCollage` |
| `internal/window` | 扩展 | 新增局部输入区穿透能力接口 `InputRegionSetter`、滚动长截图透明置顶叠加窗控制器（禁用 `FullScreen`、开启 `ContentProtection`、148px 预览条与底部胶囊避让计算）及独立看图窗构造器 | `ScrollCaptureOverlayController`、`ComputeScrollHUDLayout`、`NewImageViewerOptions` |
| `internal/ui` | 扩展 | 新增 15 枚 24×24 单色线性 SVG 图标、滚动长截图实时预览侧边条与悬浮控制条（支持待开始态拖拽框选与区域工具栏一键带选区转入）、画布窗口阴影提示胶囊、敏感打码与美化实时预览及二级属性条、独立无边框毛玻璃看图预览窗（全键盘缩放/平移/翻转/旋转/左右切图）、主面板 `⌘/⇧` 多选批量轻条与多选拼图配置浮层 | `ScrollCaptureView`、`ImageViewerView`、`BatchSelectionBar`、`CollageModalOverlay`、`CaptureOverlayActions.OnAutoRedact/OnToggleWindowShadow/OnBeautifyChange/OnSwitchToScrollCapture` |
| `main.go` & `app_batch1.go` | 扩展 | 接通 6 项 P1 能力全链路编排、UI 线程安全投递、代次防过期异步回写、设置同步与窗口资源清理；补齐 [app_batch1_test.go](../app_batch1_test.go) 全链路端到端集成测试 | `triggerScrollCapture`、`switchCaptureOverlayToScroll`、`captureWindowShadowAsync`、`runAutoRedactAsync`、`openImageViewer`、`buildCollagePreview`、`handleStitchCollage` |

### 2. 独立质量验收闭环整改记录

首轮独立验收（Verifier）在命令门禁全部通过的前提下，通过代码级深查定位并推动闭环修复了以下 5 项体验与资源管理细节：

1. **画布本地截图美化实时预览**：在 [internal/ui/capture_overlay.go](../internal/ui/capture_overlay.go) 的 `paintOverlayCanvas` 中新增 `paintBeautifyPreview`（纯 `Peek()` 绘制 4 预设纯色/渐变留白背景、柔和投影、微圆角前景与矢量标注叠加），并通过像素采样测试验证预设切换实时生效。
2. **独立看图窗清零旧像素与补齐快捷键**：在 [internal/ui/image_viewer.go](../internal/ui/image_viewer.go) 中修复切图（`PrevImage` / `NextImage`）与复用列表（`SetItems`）残留上一张图片像素的问题，同时补齐 `+`、`⌘+`、`⌘-`、`⌘0`、`⌘1` 常用缩放快捷键。
3. **滚动长截图框选、穿透时机、完成态控制条与区域工具栏一键转入**：
   - 将 [internal/ui/scroll_capture.go](../internal/ui/scroll_capture.go) 拆分为 `LocalSelectionRect()`（`Peek()`）与 `LocalSelectionRectReactive()`（`Get()`），杜绝非追踪上下文误读信号；
   - `Idle` 待开始态在 [app_batch1.go](../app_batch1.go) 与视图层均保持全窗可拖拽框选与平移调整，仅在点击「开始滚动」进入采集态后调用 `ApplyCaptureInputRegion` 穿透选区；
   - 完成态自动隐藏「暂停/继续滚动」按钮；区域截图工具栏新增「长截图」单色图标入口并接通 `OnSwitchToScrollCapture` 带当前选区无缝转入。
4. **滚动长截图后台抓帧句柄即时释放**：在 [internal/capture/scroll_session.go](../internal/capture/scroll_session.go) 的 `runLoop` 退出前通过 `defer` 立即关闭并置空 `RegionGrabber`，确保连续 3 帧静止触底或达到 `32,000 px` 高度上限时即刻释放 `ScreenCaptureKit` 过滤资源，同时保留已拼接画布供导出。
5. **滚动控制条暂停/继续状态主线程同步**：在 [app_batch1.go](../app_batch1.go) 的 `OnPause` / `OnResume` 回调中即时同步 `ScrollCaptureUIState.State`，消除连续快速点击时因异步进度队列尚未消费引起的状态错位。

## 验证结果

全部门禁检查经独立验收复测一次通过，零新增外部第三方依赖（`git diff go.mod` 为空）：

| 检查项 | 执行命令 | 实测结果 |
|---|---|---|
| 代码格式检查 | `gofmt -l .` | 无输出（全仓库格式合规） |
| 原生模块检查 | `go tool mygo native check modules/macbridge && go tool mygo native check modules/maccapture && go tool mygo native check modules/macvision` | 三大 macOS Swift 原生模块全部通过 |
| 静态分析与 MyGo 规则检查 | `go tool mygo vet` | 零告警通过 |
| 全仓库竞态与集成测试 | `go test -v -race -count=1 ./...` | **15/15 包全绿 PASS**（含全部新增 UI 视图零 `Untracked` / `StaticEffects` / `OwnedWrites` 断言与根包 10 项全链路端到端测试） |
| 视觉与文案规范审查 | 四套主题 WCAG AA 对比度门禁 + 全量新增代码禁用符号扫描 | 四套主题与美化预设对比度均 `>= 4.5:1`，无 `1px` 硬边框，零英文长破折号与禁用句式 |

## 后续待办（批次 2 推进计划）

1. **桌面贴图进阶（F-04）**：为图片贴图叠加按需隐形本地 OCR 划词层，补齐鼠标穿透对照模式的左上角微型恢复控制点与全局解绑热键，并深化文本/代码/色值桌面便利贴。
2. **24 小时轻量回收站与顺序粘贴队列（F-07 / F-09）**：落地 SQLite `v2` 迁移（回收站索引与 `paste_queue_items` 表）、低频 24 小时回收站自动物理清理调度器、回收站浏览恢复界面以及边缘悬浮顺序粘贴队列胶囊（联动底栏 `QueueCount` 与 `macbridge.SimulateKey`）。
3. **本地文本工坊与动态模板（F-10）**：新建纯 Go `internal/textlab` 包覆盖四大类内置变换、零宽字符检测一键清洗、正则查找替换与动态变量模板求值，并落地 `⌘T` 双栏无边框毛玻璃文本工坊与模板填参预览窗。
