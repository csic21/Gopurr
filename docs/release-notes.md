Gopurr 0.6.107 修复桌面后端恢复时的重复启动和误导性错误提示。

- 桌面后端在启动或退出恢复期间只会拉起一个进程；并发刷新和操作共享同一次重启，连续失败也不会无限循环。
- 旧后端连接返回的 `EOF` 会被识别为重启中的传输中断，不再把裸 `EOF` 留在界面上。
- 重新连接成功或重试后，临时错误提示会自动消失。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.107-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.107-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.107-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
