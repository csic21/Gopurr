Gopurr 0.6.85 为「共享剪贴板」加入最高 500 MiB 的文件按需传输：复制文件本身只发送元信息，接收方粘贴或保存时才经端到端加密通道传输，避免大文件占用内存或提前消耗流量。

- 按需文件传输：桌面复制单个普通文件时广播轻量元信息；macOS/Windows 在真正粘贴或点击「保存到下载」时按 256 KiB 分片加密拉取，单文件上限 500 MiB，并校验 SHA-256。
- Android：可通过系统「分享」发送任意文件；收到文件后从隐私通知或组网页保存到 `Download/Gopurr`，支持进度通知、取消和 10 分钟过期清理。
- 桌面体验：组网页显示待接收文件卡片，可直接保存到 `Downloads/Gopurr` 或忽略；文本与图片继续自动同步，文件传输不影响原有回环去重与敏感内容过滤。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.85-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.85-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.85-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.85-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
