Gopurr 0.6.102 在剪切板已经有图片时直接同步这张图，不再去读旁边的文件。

- 企业微信等应用复制截图时，会同时放入图片和一条位于应用自己容器里的文件路径。现在直接使用剪切板上的 PNG、JPEG 或 WebP，文件打不开也不再跳过同步。接收端仍按截图写入，聊天窗口和 Chrome 可以直接粘贴。
- 在访达中复制图片文件时，剪切板通常只有路径和一张 TIFF 缩略图，仍会读取原文件，避免同步缩略图。若系统拒绝读取该文件，则改用剪切板上已有的图。动图 GIF 仍按原文件传输。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.102-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.102-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.102-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
