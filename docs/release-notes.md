Gopurr 0.6.113 增强共享剪贴板：身份指纹配对、定向发送、HTML 富文本与图片保原格式。

- 身份指纹配对：首次连接后在界面展示对端指纹，密钥不一致时拒绝同步并可一键重新配对，对方重装应用后无需整组断开。
- 定向发送与手动模式：可只发送给单台在线设备；关闭「自动发送」后改用手动发送。设备离线期间复制的内容会在其重连时自动补推一次。
- HTML 富文本：从网页、Word 或 Excel 复制的表格、链接与样式可在桌面端间完整粘贴，纯文本设备自动退化为纯文本。
- 图片保原格式：JPEG、WebP、GIF 在桌面端间按原编码传输，照片不再膨胀、动图保动画；移动端仍收标准 PNG。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.113-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.113-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.113-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
