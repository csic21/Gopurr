Gopurr 0.6.156 完成 NSH 0.12 跨平台纯 TSX 桌面壳统一、全站 Tailwind 语义 token 化与 Android 原生能力收口。

- 桌面与移动端界面迁至 NSH 0.12 原生 Tailwind 语义 token class，日志列表改为增量缓存更新，并修复窄窗日志时间截断与提示条圆角细节。
- 统一 macOS / Windows / Linux 的纯 TSX 桌面入口与 `--stdio` Go 后台，补齐动态托盘菜单、Windows 全局快捷键、纯 Go Linux 应用扫描及独立打包与校验脚本；macOS 与 Windows 正式包暂保留既有宿主，待上游 NSH 补丁合并后平滑切换。
- Android 移除冗余的打开链接、纯文本复制与导入文件宿主通道，改用 NSH 0.12 原生 API。
- 从 0.6.154 或 0.6.155 升级时，桌面端仍优先下载差分补丁；本地文件不一致或补丁校验失败时自动回退完整包。
- 更新仍需退出或重启后生效。
