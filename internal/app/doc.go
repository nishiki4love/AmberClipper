/**
 * @file internal/app/doc.go
 * @description AmberClipper 应用编排层包文档。
 */

/*
Package app 是 AmberClipper 的应用编排层，负责将领域服务、表现层视图、窗口控制器与原生平台桥接装配为完整桌面应用。

# 五层架构总览

	入口层:     main (根目录 main.go，仅调用 app.Run)
	应用编排层: internal/app (本包，协调生命周期、跨模块流程与线程切换)
	表现层:     internal/ui、internal/window、internal/theme
	领域引擎层: internal/domain 及 capture、clip、ocr、pin、privacy、settings、smartrule、syncengine、textlab、update、vault、migration
	基础设施层: internal/storage (SQLite/FTS5/媒体/钥匙串边界) 与 modules/* (macOS Swift 原生模块)

# 文件职责矩阵

核心与生命周期:
  - run.go: 进程启动入口 Run、单实例约束与测试探针钩子
  - app.go: amberApp 结构体、依赖注入选项与服务装配构造函数
  - lifecycle.go: 运行时启动、后台任务托管、面板调度、设置热更新与 UI 线程投递
  - actions.go: 组装传递给表现层 internal/ui 的全部交互回调
  - window_adapter.go: MyGo 原生窗口与系统对话框适配器、主题同步与辅助函数

截图与媒体:
  - capture.go: 区域截图、延时倒计时、重复上次选区、窗口吸附与自动打码
  - scroll_capture.go: 滚动长截图叠加窗、自动与降级采集、拼接完成与导出
  - editor.go: 二次标注编辑器与速览/工坊/图片编辑的乐观并发控制
  - viewer_collage.go: 独立看图预览窗、邻近上下文、多选批量操作与多图拼图

贴图与识别:
  - pin.go: 桌面悬浮贴图创建、复制回调与全局穿透快捷键联动
  - ocr.go: 离线 Vision OCR 异步识别、浮窗展示、增强模型下载与热切换

剪贴板工作流:
  - manage.go: 分组与条目管理、光标极速列表、热键绑定与检查更新
  - trash.go: 24 小时轻量回收站加载、恢复、物理删除与清空
  - queue.go: 顺序粘贴队列与边缘悬浮胶囊窗口同步
  - textlab.go: 文本工坊独立窗口、零宽字符清洗、动态模板与纯文本直贴

隐私与智能规则:
  - security_rules.go: 会议录屏保护、规则编辑器映射、预览、保存与存量回溯
  - vault.go: 私密分组密钥生命周期、加解密检索、明文防护与跨分组迁移

迁移与加密同步:
  - library_migration.go: 资料库引导定位、不可用恢复决策、迁移冻结与旧库清理
  - sync.go: 端到端加密同步启停、退避重试、局域网配对与冲突处理
  - sync_secrets.go: WebDAV 凭证的服务器归属绑定与钥匙串校验

国际化与消息:
  - i18n.go: 界面语言选择、跟随系统策略与视图外动态文案刷新
  - messages.go: 错误原因本地化映射与界面常驻文案跟随

探针:
  - perf_probe.go: 仅在 perf 构建标签下编入的真实窗口性能探针

# 线程与并发约束

  - amberApp 的领域服务与状态信号只在 UI 主线程或持锁路径下读写。
  - 所有后台 goroutine 经 goBackground 托管，退出前通过 waitBackground 等待收尾。
  - 后台任务更新 UI 状态一律经 postToUI 或 dispatchToUI 切回 UI 主线程执行。
*/
package app
