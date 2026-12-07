Gopurr 0.6.94 修复企业微信等应用粘贴共享剪贴板文件时整窗卡死的问题。

- 文件在后台完整接收后才写入真实文件剪贴板；企业微信/浏览器读取剪贴板时不再等待组网传输，不会再出现整窗无响应。
- 组网页会显示「正在接收」或「已就绪」，接收失败时会给出原因；接收完成后粘贴一次即可。
- 单文件上限保持 500 MiB。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.94-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.94-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.94-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.94-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
