# 2027-01-01 · 原生 Go UI 像素级视觉还原与质感打磨

## 本轮目标

严格对照 Stitch 项目 `AmberClipper macOS UI Exploration` 五套定稿界面与 [DESIGN.md](../DESIGN.md) 视觉规范，对纯 Go + MyGo `v1.0.0-beta.19` 原生 GPU UI（`internal/theme`、`internal/window`、`internal/ui`）执行像素级视觉还原与交互质感打磨，彻底贯彻无边框（Borderless）扁平磨砂毛玻璃设计语言，并精简界面冗余说明文案。

## 完成事项

### 1. 毛玻璃材质穿透与系统原生字体栈
- **双层原生毛玻璃叠加**：在 [panel.go](../internal/ui/panel.go)、[ocr_modal.go](../internal/ui/ocr_modal.go)、[settings_view.go](../internal/ui/settings_view.go) 顶层视图中将 `ui.Current().Root()` 背景显式设为透明，确保独立搜滤胶囊条与主悬浮面板之间的 `14px` 缝隙及外围留白完整透出 macOS `NSVisualEffectView`（浅色 `VibrancyPopover` / 深色 `VibrancyHUD`）。
- **语义主题与阴影精细化**：在 [theme.go](../internal/theme/theme.go) 中补充 `IconHoverBg`、`CapsuleShadowColor` 与 `VibrancyKind()` 语义映射，校准四套主题（暖玉琥珀、烟熏琥珀、冰雾静蓝、松墨青灰）的 `CapsuleGlass`、`PanelGlass`、`CardDefault`、`CardHover`、`FocusedCardBg`、`InsetBg` 与极轻环境漫反射阴影色值；将二级浮窗圆角统一为 `20px`（[floating.go](../internal/window/floating.go)），并将上下吸附底坞默认高度提升至 `440px`（[layout.go](../internal/window/layout.go)）以完整承载 `286px` 五卡横向画廊。
- **零外部依赖原生字体栈**：在 [tokens.go](../internal/theme/tokens.go) 与 [styles.go](../internal/ui/styles.go) 中封装 `NativeSansFontStack`（`SF Pro Text, PingFang SC, Hiragino Sans GB, system-ui`）与 `NativeMonoFontStack`（`SF Mono, Menlo, monospace`），确保序号来源、快捷键、HEX/OKLCH 色值、代码块、链接域名、敏感凭证掩码与文件路径全部应用等宽字体。

### 2. 全套单色线性矢量图标、异步缩略图缓存与代码语法高亮
- **新增 [icons.go](../internal/ui/icons.go)**：使用 `ui.MustParseSVG` 内嵌 24 套 `24×24`、`stroke-width="1.5"` 单色线性 `ui.SVG` 矢量图标，全面替换全界面粗糙 Unicode 符号（涵盖胶囊条 5 动作图标、文件/目录图标、截图标注 9 工具及浮窗撤销/重做/复制/OCR/贴图/关闭图标）。
- **新增 [thumb_cache.go](../internal/ui/thumb_cache.go)**：实现带上限驱逐的并发安全异步缩略图缓存器，后台 goroutine 调用 `ui.DecodeBitmapScaled` 缩放解码 `MediaThumbPath` 并通过 `PostUpdate` 切回主线程刷新，避免滚动阻塞；无图或读取失败时平滑回退至极简线框微缩 UI 预览。
- **新增 [syntax.go](../internal/ui/syntax.go)**：实现轻量离线词法高亮器，配合 `ui.RichText` 与 `ui.Spans` 将代码关键字着 `StatusKeyword`、函数与声明标识符着 `StatusInfo`、字面量与动态模板 `{{…}}` 占位符着 `AccentText`。

### 3. 双件悬浮核心组件与六类无边框卡片像素级重构
- **上方独立窄搜滤胶囊条（[capsule.go](../internal/ui/capsule.go)）**：恢复居中/底坞态最大宽 `820px`、全圆角 `Radius(9999)`、`Padding(10, 20)` 单行细胶囊形态；左区 `18px` 放大镜 SVG + 无框搜索框 + 等宽 `⌘F`，中区纯文字分组（间距 `16px`，激活态 `AccentText` 加粗），右区 `28×28` 圆形无边框 SVG 按钮；默认隐藏二次筛选栏，仅当点击漏斗开关、输入搜索词或激活筛选时在胶囊与主面板之间单行展开轻量筛选条。
- **主毛玻璃面板与隐形拖拽热区（[panel.go](../internal/ui/panel.go)）**：移除顶部常驻文字拖拽条，主面板以 `Padding(20)` 直接呈现内容；顶部保留 `18px` 隐形拖拽热区（`.Group().DragWindow().OnWindowDoubleClick(ResetCenter)`），悬停时通过 `s.GroupHover` 柔和浮现 `36×4` 半透明圆角抓手条；底坞 5 卡横向画廊（单卡高 `286px`）通过 `ScrollState` + `OnScroll` 将鼠标垂直滚轮映射为横向翻页。
- **六类无边框卡片（[cards.go](../internal/ui/cards.go)）**：统一圆角 `12px`、内边距 `14px`、居中态固定高 `232px` 与三段式弹性布局；聚焦卡片采用四套主题微光底色且左上等宽 `序号 · 来源` 着 `AccentText` 加粗；色值卡片主色块居中态 `80px` / 底坞态 `96px`，自动采用 WCAG 高对比度文字色（`#C98A2C` 上使用深琥珀 `#2C1D08`）并紧贴 5 等分圆角小色阶条；敏感凭证卡片垂直居中三行并支持临时明文切换。
- **极简底栏与延展浮窗（[footer.go](../internal/ui/footer.go)、[quicklook.go](../internal/ui/quicklook.go)、[ocr_modal.go](../internal/ui/ocr_modal.go)、[capture_overlay.go](../internal/ui/capture_overlay.go)、[settings_view.go](../internal/ui/settings_view.go)）**：底栏左侧还原无中点快捷键组（`↵ 粘贴`、`⇧↵ 纯文本`、`空格 速览`、`⌘T 文本工坊`），右侧精简展示 `顺序队列 N` 或记录总数，彻底去除「纯本地离线」等冗余说明文案；统一各延展浮窗 SVG 图标、等宽数值与双栏对齐质感。

## 可视化对比验收与问题修正

通过 [render_preview_test.go](../internal/ui/render_preview_test.go) 调用 MyGo 真实 `ui.Render` 引擎导出 2x Retina 高清验收图（覆盖暖玉琥珀居中态、烟熏琥珀暗黑底坞画廊、冰雾静蓝居中态、松墨青灰暗黑居中态、展开二次筛选条态及偏好设置四主题色卡页），逐像素对照 Stitch 四套定稿设计图并修正以下实测问题：

1. **修复 MyGo `s.LineHeight` 倍数语义偏差**：初版截图发现代码块、网页链接摘要与动态模板卡片行距异常撑大，核对 MyGo 源码确认 `s.LineHeight` 接收字号倍数（如 `1.48` / `1.5`），修正后多行语法高亮、两行纯净链接与动态模板排版与 Stitch 设计稿一致。
2. **优化链接卡片折行与底行洁净度**：为长 URL 摘要启用 `s.BreakAll(true)` 避免无空格长路径产生异常空白，底部次级行收敛为追踪参数过滤数量。
3. **优化二次筛选条单行紧凑排版**：将动态高频来源应用扁平并入外层流式行，消除嵌套子行造成的意外折行留白。
4. **修复偏好设置左侧导航栏垂直居中漂移**：为双栏容器设置顶部对齐并令左侧导航栏撑满可用高度，与右侧分组卡片严丝合缝对齐。
5. **强化截图卡片无图占位微缩质感**：为极简线框微缩 UI 预览卡片补充极轻环境漫反射阴影与底框色阶层次。
6. **修复实机默认窗口尺寸裁切与底坞高度偏紧（P0）**：在 [layout.go](../internal/window/layout.go) 中新增居中期望尺寸常量（`944×656`）并将上下底坞默认高度调至 `460px`（同步对齐 [models.go](../internal/domain/models.go) 默认几何配置），在 1440×900 与 1470×956 屏幕下完整呈现双件悬浮与 3×2 网格且保留小屏工作区钳制与手动缩放下限。
7. **消除卡片沉降块过度拉伸并打磨三处排版细节（P1–P3）**：在 [cards.go](../internal/ui/cards.go) 中移除代码、链接、敏感凭证、文件、模板与文本卡片沉降块的 `s.Grow(1)` 并辅以按布局自适应的最大高度保护，改由卡体 `Justify(s.SpaceBetween)` 自然垂直居中；将截图线框内输入框文本改为左对齐垂直居中；链接卡片优先解析非空可读摘要（同步在 [monitor.go](../internal/clip/monitor.go) 保留浏览器链接附带 HTML 锚文本）并在缺省时回退纯净 URL；将敏感凭证掩码字重收轻至 `s.Regular`。

## 验证结果

1. **四套主题 WCAG AA 对比度门禁**：`internal/theme` 全面校验 4 套主题在 `Background`、`CapsuleGlass`、`PanelGlass`、`CardDefault`、`CardHover`、`FocusedCardBg`、`InsetBg` 及 `AccentSwatch` 叠层上的全部前景与状态色对比度均 ≥ `4.5:1`，全部通过。
2. **无窗口响应式与竞态检查**：
   - `gofmt -l .`：无格式差异。
   - `go tool mygo vet`：零静态分析与 MyGo 1.0 原生 UI 告警。
   - `go test -race -count=1 ./...`：全仓库 15 个 Go 与 macOS 原生 Swift 模块测试包全部通过（含新增的 `TestVisualRedesignCapsuleCardsFooterAndThemes`，强制校验 `len(tt.Untracked()) == 0` 与 `len(tt.StaticEffects()) == 0`）。
3. **构建与真机启动核验**：`go build ./...` 零告警通过，`go tool mygo dev` 顺利完成原生模块链接与开发应用包构建启动。

## 后续待办

- 接入文本工坊（`⌘T`）完整交互面板与顺序粘贴队列持久化交互。
- 在实机多桌面壁纸环境下进一步微调不同不透明度（`50%–100%`）滑块对应的玻璃色温表现。
