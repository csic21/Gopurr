Gopurr 0.6.140 完成 NSH 前端目录与主题基础设施规范化整理，并统一三端桌面的 NSH 依赖锁定。

- 整理 `native/ui` 目录：预览入口、步骤脚本与测试按 NSH 惯例分层归档，并将手机端页面拆分至 `src/mobile/`。
- 抽离共享 Lucide 图标注册表，将 `foundation.ts` 剩余硬编码色值全部收口至 `internal/app/theme.go` → `theme.json`。
- 将 Linux 桌面端的 NSH 依赖对齐至与 macOS/Windows 相同的固定提交 `138a434`，并引入 Tailwind 语义 token class 渐进迁移规范（日志页样板）。
