Gopurr 0.6.76 修复桌面概览流量图停在进入页面时的曲线、必须切换标签才看到最新采样的问题。

- 新采样从第一帧起使用真实上下行速率，曲线在同一轮界面提交中更新，不再等到动画结束或重新进入概览。
- 已有采样仍最多用 400ms 向左滑动。显示链路没有动画回调时由定时器推进，结束后停在真实采样上；减少动态效果或窗口不在前台时直接显示最终曲线。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.76-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.76-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.76-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.76-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
