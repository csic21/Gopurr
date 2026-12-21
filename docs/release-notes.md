Gopurr 0.6.137 修复 macOS 注销、重启或关机时的退出握手，避免系统误报「意外退出」或阻塞重启。

- macOS 原生 AppKit 宿主与 Go 桌面后台均禁用系统 Sudden Termination 与窗口状态恢复，按 Apple 规范通过 `NSTerminateLater` 与 `replyToApplicationShouldTerminate:` 响应应用与系统退出事件，确保系统代理恢复与会话清理完成后再确认退出。
- 退出时在主线程有序停止并释放界面视图、菜单栏托盘与运行循环，不再直接调用 `exit(0)` 或 `[NSApplication terminate:nil]`；系统重启/关机期间即使后台先于前端退出，也不会弹窗或卡住系统关机。
