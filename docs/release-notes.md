Gopurr 0.6.104 修复 Android 检查更新无法走本机代理的问题。

- 连接开启时，应用内检查更新和下载会通过正在运行的本地代理，再按当前订阅发出。不必关掉连接和组网，也不必改用其他客户端。
- 只开组网、没有打开连接时，仍然没有可走的订阅节点。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.104-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.104-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.104-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
