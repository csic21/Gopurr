Gopurr 0.6.101 让复制图片文件可以像截图一样直接粘贴到聊天窗口。

- 在访达或资源管理器中复制单个图片文件（PNG、JPEG、WebP、BMP、TIFF、HEIC 与静态 GIF）时，会读出像素并按截图同一路径同步。接收端写入 PNG 与 TIFF，微信、Chrome 等窗口可以直接粘贴。动图 GIF 仍按原文件传输，以保留动画。
- 如果系统拒绝读取受保护文件夹里的文件，剪贴板页会提示到「隐私与安全性」中允许 Gopurr 访问该文件夹。
- macOS 右上角内核状态胶囊使用系统玻璃；Windows 保持实色微透底。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.101-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.101-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.101-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
