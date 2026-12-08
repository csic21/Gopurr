Gopurr 0.6.103 修复跟随系统语言时托盘菜单仍显示英文的问题。

- 语言选择「跟随系统」且系统为简体中文时，菜单栏和托盘右键菜单现在使用中文，与窗口一致。明确选择简体中文或英文时不变。不支持的系统语言（含繁体中文）仍使用英文。
- macOS 上浮动保存条的玻璃更轻，与菜单和选择器一致。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.103-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.103-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.103-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
