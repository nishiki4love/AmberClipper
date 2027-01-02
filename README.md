# AmberClipper

面向 macOS 13.0+ 的纯本地离线截图与剪贴板一体化桌面效率工具。基于 Go 与 [MyGo](https://mygo.run/zh) 原生 GPU UI 构建，无 WebView 与前端运行时依赖，主打菜单栏常驻、全键盘流、低内存驻留以及简洁扁平的无边框毛玻璃体验。

> 当前状态：`v0.1.0` P0 功能与性能验收完成，待 Developer ID 签名与 Apple 公证后发布。进展见 [docs/](./docs/README.md)。

## 核心能力规划

- **屏幕捕获与矢量标注**：多屏区域截图、窗口吸附、延时与重复选区、实时像素取色、矢量画布标注、桌面置顶贴图与滚动长截图。
- **纯本地离线识别**：调用 macOS 原生 Vision 框架离线 OCR 与二维码解析，识别结果自动写入本地全文索引，支持以文搜图。
- **统一剪贴板资料库**：基于 SQLite（WAL）与 FTS5 全文搜索，覆盖 10 类内容自动分类、居中悬浮与四边拖动吸附主面板、空格速览、直接/纯文本粘贴、顺序粘贴队列与本地文本工坊。
- **默认隐私防护**：自动忽略密码管理器及系统隐私剪贴板标记，支持敏感凭证自动定时销毁、屏幕共享自动模糊与本地加密私密分组，全程零上传、零遥测。

## 视觉体系与主题

界面严格遵循 [DESIGN.md](./DESIGN.md) 定义的简洁、扁平、高通透磨砂毛玻璃、彻底无边框（Borderless）视觉规范：

- **默认品牌主主题（跟随 macOS 浅/深色）**：浅色「暖玉琥珀（Warm Jade Amber）」、深色「烟熏琥珀（Smoked Amber）」。
- **可选主题色包**：浅色「冰雾静蓝（Ice Mist Indigo）」、深色「松墨青灰（Pine Ink Sage）」。
- **停靠形态**：默认居中悬浮（`3×2` 卡片网格）、底部边缘吸附（`5` 卡横向画廊）及左右侧吸附抽屉态。

## 项目文档索引

| 文档 | 说明 |
|---|---|
| [Product.md](./Product.md) | 完整产品需求文档（PRD），包含模块规格、快捷键、存储设计、性能指标与 P0/P1/P2 里程碑 |
| [DESIGN.md](./DESIGN.md) | 视觉设计系统规范，包含四套主题语义 Token、毛玻璃阶梯、字体排版、组件语法与视觉红线 |
| [AGENTS.md](./AGENTS.md) | 研发与智能体协作指南，包含 MyGo 原生 UI 开发规范、验证命令与工程约束 |
| [docs/](./docs/README.md) | 开发工作日志目录，按时间线记录版本进展、技术决策与验收结果 |

## 技术栈

- **语言与运行时**：Go `1.27.5+`
- **桌面与原生 UI 框架**：`github.com/egoist/mygo v1.0.0-beta.19`（纯 Go `ui` 包 GPU 绘制，CLI 通过 `go.mod` `tool` 指令固定版本）
- **目标平台**：macOS 13.0+（优先 Apple Silicon，兼顾通用架构）

## 目录结构

```text
AmberClipper/
├── main.go                    # 应用入口、状态信号与原生 UI 视图
├── main_test.go               # 无窗口原生 UI 单元测试（ui.NewTester）
├── mygo.json                  # MyGo 应用元数据与打包配置（名称、标识、版本）
├── go.mod / go.sum            # Go 模块依赖与固定版本的 mygo CLI 工具声明
├── resources/
│   └── icon.png               # 1024×1024 应用图标资源
├── Product.md                 # 产品需求文档（PRD）
├── DESIGN.md                  # 视觉与设计系统规范
├── AGENTS.md                  # 智能体与工程开发规范
├── docs/                      # 工作日志目录（按日期记录版本进展与决策）
├── .agents/skills/mygo-skills # MyGo 官方智能体技能入口
└── .claude/skills/mygo-skills # Claude Code 兼容技能入口
```

## 快速开始

### 环境要求

- macOS 13.0 或更高版本
- Go 1.27 或更高版本（可通过 `go tool mygo doctor` 检查环境）

### 常用命令

```sh
# 1. 检查本地开发环境
go tool mygo doctor

# 2. 启动实时重载开发模式
go tool mygo dev

# 3. 运行 Go 静态分析与 MyGo 1.0 原生 UI 检查
go tool mygo vet

# 4. 运行无窗口原生 UI 单元测试
go test -v ./...

# 5. 构建 macOS 生产应用包（.app 与 .dmg，输出至 build/）
go tool mygo build

# 6. 实测响应耗时、内存与空闲 CPU（约 4 分钟，会短暂弹出截图遮罩）
scripts/perf-probe.sh
```

## 里程碑概览

- **P0（MVP 核心闭环）**：区域/延时/重复截图、核心画布标注、基础贴图、原生离线 OCR 与二维码、剪贴板自动收录与 10 类分类、居中与四边吸附主面板、全文搜索与空格速览、直接/纯文本粘贴、隐私忽略与凭证自动销毁。
- **P1（效率增强版）**：滚动长截图、窗口透明阴影捕获、本地一键敏感打码、本地截图美化、贴图穿透与划词取字、多选拼图、24 小时回收站、顺序粘贴队列、文本工坊与动态模板、加密私密分组。
- **P2（进阶扩展版）**：邻近复制上下文关联、局域网与 WebDAV 端到端加密同步、自定义存储目录无损迁移、中英文切换。
