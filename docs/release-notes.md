Gopurr 0.6.136 将 macOS 桌面端从 Mac Catalyst 迁移至原生 AppKit Rust 宿主（需 macOS 14.0 Sonoma 及以上 Apple Silicon）。

- macOS 窗口改由 NSH 原生 AppKit Rust 宿主（`nsh-platform-macos`）驱动，架构与 Windows、Linux 桌面端统一，不再在 UI 进程中嵌入第二个 Go 运行时（`libgopurr.a`），同步退役 Mac Catalyst 与本地 iOS Simulator 预览宿主。
- 最低系统要求调整为 macOS 14.0（Sonoma）；保留原应用身份、数据目录与 Ed25519 整包签名更新信任，现有版本可直接应用内更新，订阅、规则覆写与偏好保持不变。
- 支持静默启动与程序坞图标策略的无闪烁初始化、原生 38pt 透明标题栏拖动、标准 macOS 菜单栏快捷键与轻量模式视图释放，并修复 AppKit 下拉选择器的键盘焦点交接。
