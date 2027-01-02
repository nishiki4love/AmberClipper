---
name: "AmberClipper macOS 设计系统"
description: "基于 5 套定稿界面提炼的 AmberClipper 无边框扁平毛玻璃设计系统，覆盖暖玉琥珀、烟熏琥珀、冰雾静蓝与松墨青灰四套主题。"
---

# AmberClipper 设计系统（macOS 13.0+）

> **适用版本**：基于画布定稿的 5 套主界面变体（底坞横向画廊、暖玉琥珀居中态、烟熏琥珀暗黑底坞、冰雾静蓝居中态、松墨青灰暗黑居中态）与产品需求文档提炼，作为后续模块扩展与 SwiftUI / AppKit / Web 原型落地的唯一视觉规范。

---

## 1. 设计哲学与视觉气质

- **产品定位**：面向软件开发者、界面设计师与高频信息整理者的 **纯本地离线 macOS 效率工具**（截图 + 剪贴板 + 离线 OCR + 文本工坊）。
- **核心材质**：**简洁、扁平（Flat）、高通透磨砂毛玻璃（Frosted Glass）**，依靠半透明玻璃雾面差、精准排版留白与单色细线条图标建立层级。
- **彻底无边框（Borderless）**：零 `1px` 卡片外框线、零列表分割实线、零输入框描边、零带框按钮。层级完全由「背景桌面光影 → 主面板毛玻璃 → 卡片半透明平面 → 内嵌预览块」的透明度阶梯自然拉开。
- **去徽章化克制排版**：不堆砌彩色小胶囊标签；所有元信息（来源应用、OCR 状态、行数、对比度、销毁倒计时）均以次级纯文字配合中点 `·` 轻量分隔。
- **桌面呼吸感**：悬浮面板不铺满屏幕，四周留出充足桌面空间，顶部仅保留安静的 macOS 菜单栏（`h-7`），不设厚重网页后台式应用横幅。

---

## 2. 多主题语义化色彩与毛玻璃材质 Token

### 2.1 主题层级与切换约定

1. **默认品牌主主题（跟随 macOS 系统浅 / 深色自动切换）**：
   - **浅色默认 — 暖玉琥珀（Warm Jade Amber）**：温和通透的暖玉浅底，搭配温润克制的香槟琥珀焦点与样本色阶。
   - **深色默认 — 烟熏琥珀（Smoked Amber）**：沉静低饱和暗夜岩灰玻璃，保留香槟琥珀焦点点缀，确保暗色下代码与文字高对比易读。
2. **可选主题色包（偏好设置中按需切换）**：
   - **浅色可选 — 冰雾静蓝（Ice Mist Indigo）**：北欧冷调浅灰蓝抽象底景与冷白磨砂玻璃，焦点切换为冷静精准的冰海靛蓝。
   - **深色可选 — 松墨青灰（Pine Ink Sage）**：幽林深松墨青灰玻璃，焦点与状态切换为温润耐看的浅苔玉鼠尾草绿。

### 2.2 毛玻璃材质与无边框透明度阶梯

| 层级 | 材质与模糊参数 | 浅色模式（暖玉 / 冰雾） | 深色模式（烟熏 / 松墨） |
| :--- | :--- | :--- | :--- |
| **顶部 macOS 菜单栏** | `backdrop-filter: blur(24px)` | `rgba(255, 255, 255, 0.30–0.35)` | `rgba(0, 0, 0, 0.30)` |
| **独立窄搜滤胶囊条** | `backdrop-filter: blur(40px)` | `rgba(255, 255, 255, 0.65–0.70)` | `rgba(20, 23, 30, 0.78)` / `rgba(19, 27, 24, 0.78)` |
| **主悬浮毛玻璃面板** | `backdrop-filter: blur(64px)` | `rgba(255, 255, 255, 0.60–0.68)` | `rgba(20, 23, 30, 0.76)` / `rgba(19, 27, 24, 0.78)` |
| **卡片默认层** | 无边框纯扁平半透明 | `rgba(255, 255, 255, 0.65)`（悬停 `0.75–0.78`） | `rgba(255, 255, 255, 0.05–0.06)`（悬停 `0.08–0.09`） |
| **1 号聚焦卡片层** | 主题微光半透明底色 | 暖玉 `#FBF5EA` @ 85% / 冰雾 `#EDF4FA` @ 85% | 烟熏 `#D6AC63` @ 12% / 松墨 `#7DA38E` @ 12% |
| **内嵌内容块（代码/链接/凭证）** | 微沉降扁平平面 | `#FAF8F4` @ 85% / `#F7F9FC` @ 90% | `rgba(0, 0, 0, 0.25)` |
| **环境悬浮微阴影** | 极轻环境漫反射（无硬边） | `0 24px 64px -16px rgba(31, 29, 26, 0.09)` | `0 28px 72px -16px rgba(0, 0, 0, 0.48)` |

> **macOS 原生映射建议**：主面板与胶囊条对应 `NSVisualEffectView` 的 `.hudWindow` / `.popover` 材质（`state = .active`），叠加极低不透明度主题色滤层以复刻上述色温。

### 2.3 四套主题精确色值与 5 级色阶（HEX / RGBA / OKLCH）

| 主题名称 | 主文本 Ink | 次级文本 Muted | 主焦点色 Accent | 5 级色阶（100 / 300 / 500 / 700 / 900） |
| :--- | :--- | :--- | :--- | :--- |
| **暖玉琥珀**（浅色默认） | `#1F1D1A` | `#57534E` | `#855410`（文字）/ `#C98A2C`（色块 `oklch(0.67 0.13 72)`） | `#FBF5EA` · `#E6CB9A` · `#C98A2C` · `#855410` · `#2C1D08` |
| **烟熏琥珀**（深色默认） | `#F3F4F6` | `#9CA3AF` | `#D6AC63`（文字）/ `#C98A2C`（色块 `oklch(0.67 0.13 72)`） | `#F3E4C8` · `#E6CB9A` · `#D6AC63` · `#C98A2C` · `#855410` |
| **冰雾静蓝**（浅色可选） | `#111827` | `#4B5563` | `#244B70`（文字）/ `#3B6E9C`（色块 `oklch(0.53 0.09 245)`） | `#EDF4FA` · `#ACCBE6` · `#3B6E9C` · `#244B70` · `#10253A` |
| **松墨青灰**（深色可选） | `#ECF2EF` | `#A3B3AC` | `#9BB8A8`（文字）/ `#7DA38E`（色块 `oklch(0.68 0.05 158)`） | `#C5D7CD` · `#9BB8A8` · `#7DA38E` · `#5E8771` · `#3B5949` |

### 2.4 语义状态色与对比度规范

- **对比度合格 / 成功（WCAG AA）**：浅色 `#15803D` / 深色 `#4ADE80`（用于色值对比度标识如 `6.8:1`、`5.4:1`）。
- **网页链接 / 代码函数**：浅色 `#0369A1` / 深色 `#60A5FA`（冰雾主题复用 `#244B70`，松墨主题复用 `#9BB8A8`）。
- **敏感凭证销毁倒计时警示**：浅色 `#B91C1C` / 深色 `#F87171`（用于 `82s 销毁` 警示提示）。
- **语法关键词高亮**：浅色 `#6D28D9` / 深色 `#A78BFA`。
- **可访问性底线**：所有正文字号与元信息文字在毛玻璃叠加底景后对比度均需 **≥ 4.5:1**；主色块 `#C98A2C` 上放置文字时须使用深琥珀 `#2C1D08`（对比度 > 7:1），避免纯白字对比度不足。

### 2.5 机器可解析色彩 Token（Colors）

```yaml
colors:
  champagne-100: "#FBF5EA"
  champagne-200: "#F3E4C8"
  champagne-300: "#E6CB9A"
  champagne-400: "#D6AC63"
  champagne-500: "#C98A2C"
  champagne-600: "#A86E1A"
  champagne-700: "#855410"
  champagne-800: "#5E3B0A"
  champagne-900: "#2C1D08"
  mist:
    surface: "#FFFFFF"
    panel: "#F7F9FC"
    ink: "#111827"
    ink-muted: "#4B5563"
    ink-subtle: "#6B7280"
  jade:
    surface: "#FAF8F4"
    card: "#FFFFFF"
    ink: "#1F1D1A"
    ink-muted: "#57534E"
    ink-subtle: "#78716C"
  obsidian:
    surface: "#14171E"
    card: "#1E222B"
    ink: "#F3F4F6"
    ink-muted: "#9CA3AF"
    ink-subtle: "#6B7280"
  ice-100: "#EDF4FA"
  ice-200: "#D6E6F4"
  ice-300: "#ACCBE6"
  ice-400: "#6F9EC7"
  ice-500: "#3B6E9C"
  ice-700: "#244B70"
  ice-900: "#10253A"
  pine:
    surface: "#131B18"
    card: "#1B2622"
    ink: "#ECF2EF"
    ink-muted: "#A3B3AC"
  sage-200: "#C5D7CD"
  sage-300: "#9BB8A8"
  sage-400: "#7DA38E"
  sage-500: "#5E8771"
  sage-700: "#3B5949"
  sage-900: "#1A2921"
  status-green: "#15803D"
  status-green-dark: "#4ADE80"
  status-blue: "#0369A1"
  status-blue-dark: "#60A5FA"
  status-red: "#B91C1C"
  status-red-dark: "#F87171"
  status-purple: "#6D28D9"
  status-purple-dark: "#A78BFA"
  light:
    primary: "#855410"
    on-primary: "#FFFFFF"
    surface: "#FFFFFF"
    on-surface: "#111827"
  dark:
    primary: "#D6AC63"
    on-primary: "#14171E"
    surface: "#14171E"
    on-surface: "#F3F4F6"
```

---

## 3. 字体与排版体系

- **中英文无衬线字体栈**：`'Instrument Sans', -apple-system, BlinkMacSystemFont, "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif`（macOS 原生落地对应 `SF Pro Text` / `PingFang SC`）。
- **代码与快捷键等宽字体栈**：`'Spline Sans Mono', ui-monospace, SFMono-Regular, Menlo, monospace`（用于数字速贴序号 `1`–`6`、快捷键提示 `⌘F` / `⌘⇧V`、HEX/OKLCH 色值、代码片段与文件路径）。
- **元信息轻量分隔约定**：所有次级信息统一使用中点 `·` 连接（如 `1 · 本机截图`、`标注 · 贴图 · 提字`、`HEX · RGB · OKLCH`、`顺序队列 3 · 纯本地离线`），严禁使用斜杠 `/` 堆砌或带框小标签。

```yaml
typography:
  display-md:
    fontFamily: "Wix Madefor Display"
    fontSize: 22px
    fontWeight: 700
    lineHeight: 28px
    letterSpacing: -0.3px
  title-lg:
    fontFamily: "Wix Madefor Display"
    fontSize: 16px
    fontWeight: 600
    lineHeight: 22px
    letterSpacing: -0.1px
  title-md:
    fontFamily: "Instrument Sans"
    fontSize: 14px
    fontWeight: 600
    lineHeight: 20px
    letterSpacing: 0px
  body-md:
    fontFamily: "Instrument Sans"
    fontSize: 13px
    fontWeight: 400
    lineHeight: 19px
    letterSpacing: 0px
  body-sm:
    fontFamily: "Instrument Sans"
    fontSize: 12px
    fontWeight: 400
    lineHeight: 17px
    letterSpacing: 0px
  label-md:
    fontFamily: "Instrument Sans"
    fontSize: 12px
    fontWeight: 500
    lineHeight: 16px
    letterSpacing: 0px
  label-sm:
    fontFamily: "Instrument Sans"
    fontSize: 12px
    fontWeight: 500
    lineHeight: 14px
    letterSpacing: 0px
  mono-sm:
    fontFamily: "Spline Sans Mono"
    fontSize: 12px
    fontWeight: 500
    lineHeight: 15px
    letterSpacing: 0px
  mono-xs:
    fontFamily: "Spline Sans Mono"
    fontSize: 12px
    fontWeight: 500
    lineHeight: 14px
    letterSpacing: 0px
```

---

## 4. 空间布局、圆角与窗口停靠形态规范

### 4.1 标志性双件悬浮结构

主界面由两个分离但视觉对齐的无边框毛玻璃部件组成，垂直间距 `14px`（`gap-3.5`）：
1. **上方独立窄搜滤胶囊条**：固定宽 `820px`、全圆角 `rounded-full`、内边距 `px-5 py-2.5`。
2. **下方大圆角毛玻璃主面板**：圆角 `20px`（`rounded-xl`）、内边距 `20px`（`p-5`），内部卡片间距 `14px`（`gap-3.5`）。

### 4.2 窗口停靠形态规范

| 停靠形态 | 主面板尺寸与位置 | 内部网格与卡片规格 | 适用场景 |
| :--- | :--- | :--- | :--- |
| **居中悬浮态**（默认态） | 宽 `920px`，屏幕正中悬浮，四周保留充足桌面留白 | `3×2` 六卡网格，单卡高 `232px` | `⌘⇧V` 快速呼出、高密度扫视与数字键 `1`–`6` 速贴 |
| **底部吸附态**（底坞画廊） | 宽 `1200px`，贴近底部留 `28px` 边距，顶部留白 ≥ 40% | `5` 卡横向并排画廊，单卡高 `286px` | 宽屏视觉预览、长截图/色值并排对比 |
| **左右侧吸附抽屉态**（后续扩展） | 宽 `380px`，高度占屏幕可用高度 `88%`，距侧边 `16px` | 单列紧凑卡片流（胶囊条缩为单行搜索+筛选图标） | 配合 IDE / Figma 分屏对照粘贴 |

### 4.3 间距与圆角 Token

```yaml
spacing:
  gutter-xs: 4px
  gutter-sm: 8px
  gutter-md: 12px
  gutter-lg: 16px
  gutter-xl: 24px
  panel-pad: 20px
```

```yaml
rounded:
  xs: 4px
  sm: 6px
  DEFAULT: 8px
  md: 12px
  lg: 16px
  xl: 20px
  full: 9999px
```

```yaml
motion:
  state-change:
    duration: 100ms
    delay: 0ms
    timingFunction: ease-out
```

---

## 5. 核心组件与 6 类卡片语法规范

### 5.1 独立悬浮窄搜滤胶囊条

- **左区（搜索）**：单色放大镜图标（`18px`）+ 无边框输入框（`搜索剪贴板、OCR 文本或来源…`）+ 右侧等宽快捷键提示 `⌘F`。
- **中区（纯文字分组）**：`全部历史`（激活态加粗并着色为主焦点色）、`常用片段`、`代码与色值`、`私密加密`，纯文字切换，无背景胶囊框。
- **右区（快捷动作）**：3 个单色线性图标按钮（`28×28px` 圆形，悬停出现极轻半透明底）：区域截图 `⌘⇧A`（`crop_free`）、长截图 `⌥C`（`unfold_more`）、安全模糊（`blur_on`）。

### 5.2 统一卡片结构语法

每张卡片采用一致的三段式纵向弹性布局（`flex flex-col justify-between p-3.5 rounded-lg`）：
1. **顶部元信息行（`11px`）**：左侧 `序号 · 来源应用`（等宽体），右侧轻量单状态词（如 `已 OCR`、`6.8:1`、`14 行`、`纯净链接`、`82s 销毁`、`4.2 KB`）。
2. **中部内容呈现区**：纯扁平微缩预览或信息块（圆角 `12px` / `rounded-md`），无外框线。
3. **底部标题与动作区**：主标题（`13px font-semibold` 单行截断）+ 次级说明或无框轻文字动作（`11px`，如 `标注 · 贴图 · 提字`、`HEX · RGB · OKLCH`）。

### 5.3 六类内容卡片标准示例

1. **本机截图卡片**：微缩现代 UI 卡片预览 + 主题色 `间距 24px` 标尺线；底部动作 `标注 · 贴图 · 提字`。
2. **色值卡片**：`80–96px` 高主色块（展示 HEX 与 OKLCH）+ 下方 `5` 格等宽同色系明暗色阶条；底部标注 `HEX · RGB · OKLCH`，右上显示对比度。
3. **代码片段卡片**：内嵌沉降等宽代码块（`10.5px`），克制语法着色；底部标注语言与字符数（如 `TypeScript · 284 字符`）。
4. **网页链接卡片**：等宽域名（如 `developer.apple.com`）+ `text-balance` 摘要；右上提供 `纯净链接` 动作，底部提示已过滤追踪参数数量。
5. **敏感凭证卡片**：默认星号遮挡（`sk-live-••••••7a9f`）+ 无框 `临时显示` 切换按钮；右上红色警示 `82s 销毁`，底部注明 `仅加密内存暂存`。
6. **文件 / 动态模板卡片**：访达文件展示文档图标、文件名（`design-tokens.json`）与路径（`~/Design/AmberClipper/`），底部动作 `复制路径 · 在访达中显示`；动态模板展示 `{{date}}` 高亮变量与 `插入并替换变量` 动作。

### 5.4 底部键盘流指令条

固定于主面板最底行（`11px`）：
- **左侧操作提示**：`↵ 粘贴` · `⇧↵ 纯文本` · `空格 速览` · `⌘T 文本工坊`（按键符号加粗为主文本色）。
- **右侧状态提示**：主焦点色 `顺序队列 3` · `纯本地离线`。

---

## 6. 后续模块延展指南与视觉红线（Do / Don't）

### 6.1 后续模块延展规范

- **截图画布标注工具栏**：复用「独立窄搜滤胶囊条」的 `rounded-full` 毛玻璃形态悬浮于选区下方；单色线性工具图标（矩形、箭头、马赛克/安全模糊、序号、文字），激活态仅用主题微光圆底，不加外描边。
- **空格速览弹窗（Quick Look）**：采用居中悬浮单卡放大态（`w-[640px] rounded-xl` 毛玻璃），顶部保留 `序号 · 来源` 与无框操作 `标注 · 贴图 · 提字`，下方直接展示完整高清图与可划选的离线 OCR 文本块。
- **桌面贴图（Pin to Screen）**：极简无边框圆角悬浮窗（`rounded-lg`），仅保留轻环境微阴影，悬停时浮现半透明单行工具微条（透明度调节、缩放、关闭）。
- **文本工坊（⌘T）**：沿用居中悬浮双栏无边框毛玻璃结构，左侧为纯文本转换规则列表（去空行、JSON 格式化、大小写、正则清洗），右侧为实时前后对比与一键复制。
- **偏好设置（Preferences）**：采用左侧精简分组 + 右侧无框表单的毛玻璃窗口；主题切换区直接以 4 个微缩色卡预览「暖玉琥珀 / 烟熏琥珀 / 冰雾静蓝 / 松墨青灰」。

### 6.2 视觉红线（Do / Don't）

- **Do**：始终通过半透明玻璃层差、留白与字重建立结构；保持 1 号聚焦卡片与其余卡片的柔和对比；所有图标统一为单色细线条（`wght 300`）。
- **Don't**：
  1. **禁止任何 `1px` 硬边框**（`border`、`ring-1`、实线分割线 `border-t`/`border-b`）。
  2. **禁止厚重纯黑投影与拟物高光**（拒绝 `shadow-2xl` 强轮廓与立体斜面）。
  3. **禁止彩色/带框小胶囊堆砌**（来源、标签、动作均不套边框胶囊）。
  4. **禁止霓虹高饱和发光**（即使深色模式也必须使用低饱和温润的香槟金或鼠尾草绿）。
  5. **禁止网页后台式重顶栏**（不在面板内放置大 Logo 横幅或两层以上工具栏）。
  6. **禁止低对比度灰字**（浅/深色毛玻璃上所有文字对比度必须 ≥ 4.5:1）。
