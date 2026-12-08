Gopurr 0.6.106 修复用一段时间后无法连接组网、剪贴板也不再同步的问题。

- 桌面后端退出后，界面会重新拉起它并继续当前操作。连接组网、刷新和共享剪贴板不再停在已取消的连接上。
- 已经开启的共享剪贴板不再反复改写组网防护设置。
- 一台设备暂时联系不上时，下一份复制不会再被它拖住。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.106-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.106-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.106-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
