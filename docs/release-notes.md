Gopurr 0.6.95 修复共享剪贴板复制图片后接收端没有内容、传输中断的问题。

- 剪贴板图片使用独立稳定快照传输，接收期间再次复制不会让上一份文件失效。
- 文件接收失败自动重试一次，并清理中断留下的空暂存目录。
- 企业微信/浏览器读取剪贴板时不会等待组网传输；接收完成后粘贴一次即可。
- 单文件上限保持 500 MiB。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.95-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.95-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.95-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.95-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
