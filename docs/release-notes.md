Gopurr 0.6.126 调整 Android VPN 常驻通知的按钮位置，并修复桌面流量图的滑动动效。

- Android 通知：「发剪贴板」与「断开连接／断开组网」按钮从速率区下方的动作行移到右侧竖排，通知底部不再多占一行，整体更紧凑；速率与累计字节显示不变。
- 桌面流量图：修复 0.6.125 中滑动动效未生效、曲线每秒硬跳一格的问题，恢复平稳左移。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.126-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.126-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.126-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
