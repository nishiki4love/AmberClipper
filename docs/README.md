# 工作日志目录（docs）

本目录用于沉淀 **AmberClipper** 开发过程中的工作日志、阶段进展、技术决策与验收记录，便于按时间线回溯各版本演进。

## 命名与记录约定

- **文件命名**：采用 `YYYY-MM-DD-<主题>.md`（例如 `2026-12-31-v0.1.0-init.md`）。
- **建议结构**：每篇日志简明包含「本轮目标」「完成事项」「验证结果」「后续待办」四部分，使用简体中文记录关键决策原因与变更路径。

## 日志索引

| 日期 | 主题 | 文件 |
|---|---|---|
| 2026-12-31 | v0.1.0 初始化与基准文档落地 | [2026-12-31-v0.1.0-init.md](./2026-12-31-v0.1.0-init.md) |
| 2026-12-31 | Iteration 1 核心架构与剪切板 MVP 落地 | [2026-12-31-iteration1-architecture-mvp.md](./2026-12-31-iteration1-architecture-mvp.md) |
| 2027-01-01 | Iteration 2 截图、标注、桌面贴图与离线 OCR 全闭环落地 | [2027-01-01-iteration2-capture-pin-ocr.md](./2027-01-01-iteration2-capture-pin-ocr.md) |
| 2027-01-01 | 原生 Go UI 像素级视觉还原与质感打磨 | [2027-01-01-ui-visual-redesign.md](./2027-01-01-ui-visual-redesign.md) |
| 2027-01-01 | P0 缺口补齐与 MVP 收口验收（含性能实测与公证清单） | [2027-01-01-mvp-p0-closure.md](./2027-01-01-mvp-p0-closure.md) |
| 2027-01-01 | macOS 真窗口端到端测试与开发规范 | [2027-01-01-desktop-e2e.md](./2027-01-01-desktop-e2e.md) |
| 2027-01-01 | 批次 1（P1）截图进阶、独立看图窗与多选拼图落地 | [2027-01-01-batch1-capture-viewer-collage.md](./2027-01-01-batch1-capture-viewer-collage.md) |
| 2027-01-01 | 批次 2（P1）贴图进阶、24 小时回收站、顺序粘贴队列与本地文本工坊落地 | [2027-01-01-batch2-pin-trash-queue-textlab.md](./2027-01-01-batch2-pin-trash-queue-textlab.md) |
| 2027-01-01 | 批次 3（P1）智能分组、屏幕共享自动模糊、加密私密分组与增强 OCR 框架落地 | [2027-01-01-batch3-smartrule-vault-ocr.md](./2027-01-01-batch3-smartrule-vault-ocr.md) |
| 2027-01-01 | P1 + P2 研发交接文档（含历史断点现场与待用户决定的事项） | [2027-01-01-handoff-p1-p2.md](./2027-01-01-handoff-p1-p2.md) |
| 2027-01-02 | 批次 4（P2）上下文关联、端到端加密同步、资料库迁移与中英文切换落地 | [2027-01-02-batch4-context-sync-migration-i18n.md](./2027-01-02-batch4-context-sync-migration-i18n.md) |
| 2027-01-02 | 跨平台适配评估（Windows 11、Linux X11、Linux Wayland） | [2027-01-02-cross-platform-assessment.md](./2027-01-02-cross-platform-assessment.md) |
| 2027-01-02 | P1 + P2 功能分支合并回 feat/v0.1.0-init（重复功能取舍、审查修复与性能复测） | [2027-01-02-merge-p1-p2-into-v0.1.0.md](./2027-01-02-merge-p1-p2-into-v0.1.0.md) |
| 2027-01-02 | 根目录架构收敛与 `internal/app` 领域分层 | [2027-01-02-app-layer-architecture.md](./2027-01-02-app-layer-architecture.md) |
