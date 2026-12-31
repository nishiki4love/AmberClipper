# 2027-01-01 · Iteration 2 截图、标注、桌面贴图与离线 OCR 全闭环落地

## 本轮目标

完成 **AmberClipper** 第二阶段（Iteration 2）核心 P0 能力构建与全局装配，打通从 macOS 原生屏幕捕获与离线 Vision 识别模块、多屏冻结选区与 9 工具矢量标注引擎、桌面悬浮贴图管理器、离线 OCR 与多二维码解析服务，到无边框毛玻璃原生交互视图以及 `main.go` 端到端闭环的全部链路，并通过全仓库 `-race` 集成测试、三大 Swift 原生模块校验与 MyGo 静态规则门禁。

## 完成事项

### 1. 架构演进总览

本轮在 Iteration 1 统一资料库（SQLite WAL + FTS5 + MediaStore）与双件悬浮剪贴板主面板的基础上，新增 `modules/maccapture`、`modules/macvision`、`internal/capture`、`internal/pin` 与 `internal/ocr` 五个业务和原生模块，并扩展 `internal/domain`、`internal/settings`、`internal/window`、`internal/ui` 及 `main.go`，使截图、取色、标注、贴图与离线识字全部汇入同一份本地资料库与检索体系：

```mermaid
flowchart TB
    subgraph Entry["应用装配与全链路编排 (main.go)"]
        App["amberApp 编排器<br/>依赖注入 / 权限静默前置 / UI 线程安全投递 / 生命周期清理"]
    end

    subgraph Presentation["原生无边框毛玻璃界面与窗口控制层"]
        UI["internal/ui<br/>全屏冻结遮罩 / 9 工具画布 / 二次标注窗 / OCR 与二维码浮窗 / 倒计时胶囊 / 设置五分页"]
        Win["internal/window<br/>PanelController / CaptureOverlayController / CountdownOverlayController / FloatingSheet"]
        Pin["internal/pin<br/>桌面悬浮贴图引擎 / 8 向等比缩放 / 滚轮缩放与透明度 / 跨空间 / 编辑热更新"]
    end

    subgraph DomainCore["截图、识字与剪贴板领域层"]
        Cap["internal/capture<br/>多屏冻结会话 / 窗口吸附 / 像素取色 / 9 工具矢量画布 / 离线合成渲染"]
        OCR["internal/ocr<br/>离线 Vision OCR / 多栏表格排版 / 多二维码安全协议校验 / FTS5 自动回写"]
        Clip["internal/clip & privacy & settings<br/>剪贴板防回环 / 隐私拦截与销毁 / 截图与贴图持久化配置"]
    end

    subgraph DataNative["统一资料库与 macOS Swift 原生模块"]
        Store["internal/storage<br/>SQLite WAL + FTS5 以文搜图 / MediaStore 原图与缩略图"]
        NativeCap["modules/maccapture<br/>ScreenCaptureKit 冻结帧 / 录屏权限静默检测 / 叠加窗提级 / 贴图跨空间 / CoreText"]
        NativeVis["modules/macvision<br/>Apple Vision 离线中英 OCR / 多二维码检测 / 左上角坐标归一化"]
        NativeBridge["modules/macbridge<br/>NSPasteboard 原子读写 / 访达定位 / 浏览器安全打开 / AX 权限"]
    end

    App --> UI
    App --> Win
    App --> Pin
    App --> Cap
    App --> OCR
    App --> Clip
    Cap --> NativeCap
    Cap --> NativeBridge
    Cap --> Store
    OCR --> NativeVis
    OCR --> Store
    Pin --> NativeCap
    UI --> Cap
    UI --> OCR
    Win --> NativeCap
```

### 2. 全仓库新增与扩展模块清点

| 包路径 | 变更类型 | 核心职责与交付摘要 | 关键导出接口 |
|---|---|---|---|
| `modules/maccapture` | 新增 | Swift 原生屏幕捕获与窗口控制模块及内存替身：静默检测与显式请求屏幕录制权限、Retina 多屏拓扑与光标定位、`ScreenCaptureKit` 冻结帧抓取、可见窗口 Z-Order 枚举、屏幕保护层级叠加窗提级、贴图跨全屏空间配置、CoreText 多行文本 RGBA 光栅化 | `Capturer`、`NewCapturer`、`NewFakeCapturer`、`DisplayInfo`、`CapturedDisplay`、`WindowInfo` |
| `modules/macvision` | 新增 | Swift 原生离线 Vision 识别模块及内存替身：基于 macOS 内置 Apple Vision 框架离线识别简繁中文与英文、检测单张图片中的单个或多个二维码，并将左下角坐标统一归一化至左上角原点 | `Recognizer`、`NewRecognizer`、`NewFakeRecognizer`、`RecognizeResult`、`BarcodeItem` |
| `internal/capture` | 新增 | 多屏坐标换算、窗口吸附、放大镜 11x11 像素采样、按 `Q` 直出色值卡片、9 工具矢量标注画布（矩形、椭圆、箭头、画笔、像素马赛克与可分离二维高斯模糊、多行文字、高亮、自动序号、吸管，含多步撤销重做与序号回退）、离线抗锯齿合成渲染、PNG/JPG 编码落盘与重复选区断屏回退 | `Service`、`NewService`、`Session`、`AnnotationCanvas`、`CompositeImage`、`EncodeImage`、`NewCapturerTextRasterizer` |
| `internal/pin` | 新增 | 桌面无边框置顶悬浮贴图引擎：支持图片与文本/代码/色值卡片贴图、多实例并发安全管理、20% 至 400% 滚轮与 8 向隐藏热区等比缩放、`⌥` 滚轮不透明度调节、鼠标穿透对照、跨全屏空间同步与二次标注保存后实时刷新原贴图 | `Manager`、`NewManager`、`PinView`、`PinViewState`、`WindowFactory`、`SpacesConfigurator` |
| `internal/ocr` | 新增 | 纯本地离线 OCR 与二维码解析领域服务：并发执行文字识别与二维码检测、多栏与表格排版整理、安全 `http`/`https` 协议白名单校验（拦截 `javascript:`、`file:` 等危险协议）、自动回写 SQLite FTS5 索引以打通「以文搜图」 | `Service`、`NewService`、`AnalysisResult`、`AnalyzeOptions`、`FormatBlocksLayout`、`IsSafeHTTPURL` |
| `internal/domain` & `internal/settings` | 扩展 | 增补截图自动保存、默认图片格式、默认保存目录、手动保存模式、截图隐藏主面板、贴图跨空间、二维码自动打开（默认关闭）与 `LastCaptureRegion` 持久化结构，同时完整向后兼容旧版配置 JSON | `ImageFormat`、`ManualSaveMode`、`LastCaptureRegion`、`EffectiveScreenshotSaveDir`、`SetLastCaptureRegion` |
| `internal/window` | 扩展 | 新增全屏捕获叠加窗控制器（零 FullScreen 动画、负坐标外接副屏与原焦点恢复）、延时截图倒计时胶囊小窗控制器（光标屏右上角避让菜单栏、非抢占焦点与防截屏保护）及无边框毛玻璃二级浮窗规范构造器 | `CaptureOverlayController`、`CountdownOverlayController`、`NewFloatingSheetOptions` |
| `internal/ui` | 扩展 | 新增全屏截图遮罩与二次标注双模画布视图、单键 `1` 至 `9` / `Q` / `Shift` / `R` / `S` / `↵` / `⌘C` / `⌘Z` / `Esc` 快捷键体系、延时倒计时胶囊视图、离线 OCR 与二维码结果浮窗、设置中心「截图与保存」分页、画布单键速查以及屏幕录制权限检测与请求按钮 | `CaptureOverlayView`、`CaptureOverlayState`、`CountdownOverlayView`、`OCRWindowView`、`OCRWindowState` |
| `main.go` & `main_test.go` | 扩展 | 移除全部二期占位回调，装配 `captureSvc`、`pinMgr`、`ocrSvc` 与全部二级浮窗控制器，补齐依赖注入与优雅退出清理；新增 5 组覆盖权限拦截、截图入史、取色、离线 OCR 以文搜图、贴图同步及设置联动的端到端集成测试 | `amberAppOptions`、`amberApp`、7 项根包端到端集成测试 |

### 3. 关键技术决策

1. **权限静默前置与零空黑窗**：区域截图、延时截图、重复上次选区与截图直出 OCR 均先通过 `CGPreflightScreenCaptureAccess` 静默校验屏幕录制权限。未授权时直接弹出按需权限引导浮层并终止流程，既不触发系统打扰弹窗，也不创建空白捕获窗或倒计时窗。
2. **重复选区断屏回退零重复抓帧**：当 `RepeatLastCapture` 检测到历史选区缺失、外接显示器断开或坐标越界时，服务先通过 `OnRepeatFallback` 提示原因，随后在 `InteractSession` 中将 `PrepareSession` 已抓取的冻结帧与窗口拓扑直接移交至交互式全屏遮罩，避免同一回退路径触发两次 `CaptureDisplayFrame`。
3. **延时截图代次防护与零遮挡抓帧**：延时倒计时在独立托管协程中运行，支持随时点击「取消」或按 `Esc` 中止。引入 `countdownGen` 单调递增代次标识，避免倒计时协程退出时的 `defer cancel()` 误杀投递到 UI 线程的截图启动任务；倒计时归零瞬间先销毁胶囊小窗，再执行画面冻结。
4. **桌面贴图与历史卡片双向实时同步**：点击贴图悬浮微条「编辑」或历史图片「标注」均复用无边框毛玻璃 `CaptureModeImageEditor` 画布。保存时按需调用 `pinMgr.UpdatePinImage` 实时刷新原贴图窗口内容，并提供「覆盖原卡片」与「另存为新记录」两种统一资料库落盘策略。
5. **纯本地离线 Vision OCR 与安全二维码策略**：`OnTriggerOCR` 与 `⌘⇧T` 均在受 `bgWG` 托管的后台协程中执行 `ocrSvc.AnalyzeClipItem`，采用递增 `ocrReqSeq` 丢弃过期异步结果，完成后经 `postToUI` 切回 UI 主线程更新结果浮窗与主面板列表（即时呈现 `已 OCR` 并立即可通过 FTS5「以文搜图」检索）。二维码默认关闭自动跳转，且在服务层与 UI 层双重校验 `http`/`https` 白名单。
6. **无头端到端测试线程队列模型**：`main_test.go` 通过 `testUIQueue` 将后台协程的 `postToUI` 回调串行派发回测试主协程消费，真实还原 macOS `Window.Update` 线程边界，确保全仓库在 `-race` 竞态检测与 `tt.Untracked()` / `tt.StaticEffects()` 零泄漏断言下稳定通过。

## 验证结果

全部最终门禁检查在 macOS 宿主环境下一次通过：

| 检查项 | 执行命令 | 实测结果 |
|---|---|---|
| 代码格式检查 | `gofmt -l .` | 无输出（全仓库格式完全合规） |
| 原生桥接模块检查 | `go tool mygo native check modules/macbridge` | `Built native module macbridge` / `Native module modules/macbridge is fine` |
| 原生捕获模块检查 | `go tool mygo native check modules/maccapture` | `Built native module maccapture` / `Native module modules/maccapture is fine` |
| 原生视觉识别模块检查 | `go tool mygo native check modules/macvision` | `Built native module macvision` / `Native module modules/macvision is fine` |
| 静态分析与 MyGo UI 规则检查 | `go tool mygo vet` | 零告警通过 |
| 全仓库竞态与集成测试 | `go test -v -race -count=1 ./...` | 15/15 包、111 项顶层测试全部 PASS（含原生 Apple Vision 实机离线中英 OCR 110ms 与双二维码识别验收） |

各包 `-race` 实测通过汇总：

- `github.com/nishiki4love/AmberClipper`：PASS (`2.903s`)
- `github.com/nishiki4love/AmberClipper/internal/capture`：PASS (`2.010s`)
- `github.com/nishiki4love/AmberClipper/internal/clip`：PASS (`1.359s`)
- `github.com/nishiki4love/AmberClipper/internal/domain`：PASS (`1.258s`)
- `github.com/nishiki4love/AmberClipper/internal/ocr`：PASS (`1.399s`)
- `github.com/nishiki4love/AmberClipper/internal/pin`：PASS (`1.735s`)
- `github.com/nishiki4love/AmberClipper/internal/privacy`：PASS (`1.352s`)
- `github.com/nishiki4love/AmberClipper/internal/settings`：PASS (`1.300s`)
- `github.com/nishiki4love/AmberClipper/internal/storage`：PASS (`11.621s`，含 `-race` 下 10,000 条混合语料 FTS5 检索测试)
- `github.com/nishiki4love/AmberClipper/internal/theme`：PASS (`1.289s`)
- `github.com/nishiki4love/AmberClipper/internal/ui`：PASS (`3.201s`)
- `github.com/nishiki4love/AmberClipper/internal/window`：PASS (`1.296s`)
- `github.com/nishiki4love/AmberClipper/modules/macbridge`：PASS (`1.349s`)
- `github.com/nishiki4love/AmberClipper/modules/maccapture`：PASS (`1.425s`)
- `github.com/nishiki4love/AmberClipper/modules/macvision`：PASS (`1.951s`)

## 后续待办（P1 演进路径）

1. **滚动长截图（F-03）**：基于已预留的 `CaptureService.StartScrollCapture` 契约与 `⌥C` 快捷键，接入滚轮事件驱动与帧重叠垂直拼接算法，在缺少辅助功能权限时平滑降级为手动缓慢滚动拼接。
2. **截图画布效率深化**：结合 `internal/ocr` 返回的文本定位框与 `internal/privacy` 的敏感凭证正则规则实现「本地一键敏感打码」；补充本地截图美化预设（微圆角、自然投影与渐变留白）以及窗口吸附透明阴影捕获。
3. **贴图进阶交互与独立看图窗（F-04 / F-05）**：为图片贴图叠加隐形本地 OCR 文本层以支持贴图内直接划词取字，完善鼠标穿透对照模式快捷键解绑，并补齐独立看图预览窗的旋转、翻转与历史翻页能力。
4. **本地增强 OCR 模型与剪贴板 P1 深化**：支持按需下载并经 SHA-256 校验的本地多语种 ONNX OCR 引擎；推进顺序粘贴队列悬浮胶囊、本地文本工坊（`⌘T`）、24 小时回收站浏览恢复界面以及本地加密私密分组（Argon2id + AES-256-GCM）。
