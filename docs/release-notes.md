Gopurr 0.6.79 进一步极简基于内置 Tailscale 组网的跨平台端到端加密「共享剪贴板」体验：移除配对码与多余「发送」按钮，打开开关即可在同组网 Gopurr 设备间自动广播互通，并新增 256 KiB 分片 AEAD 流传输与 Android 切回前台自动同步。

- 极简自动广播（零配对、单开关）：同一内置组网内已开启「共享剪贴板」的 macOS / Windows / Android 设备自动互通，无需 6 位配对码或手动点按发送按钮；每台设备仍保留「双向同步 / 仅发给它 / 仅接收它 / 暂停」方向控制、自动跳过密码管理器敏感内容与零历史留存约束。
- 大图分片加密与快速失败：载荷超过 256 KiB 自动拆分为逐片 ChaCha20-Poly1305 AEAD 加密分片流传输并逐片刷新超时，离线或未开启共享的节点 3 秒内快速跳过。
- Android 切回前台自动广播：切回 Gopurr 获得窗口焦点时自动检测系统剪贴板变更并广播，继续支持系统「分享 → Gopurr」及锁屏隐藏正文的 `VISIBILITY_PRIVATE` 一键复制通知。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.79-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.79-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.79-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.79-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
