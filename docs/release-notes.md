Gopurr 0.6.119 修复移动端卡片边框在圆角转角断开的问题。

- 边框断角修复：分组卡与列表卡的边框改由裁剪外的叠层重绘。此前这类卡在 Android 上边框会在圆角转角断开（连接页「设备组网」卡右下角明显可见，与上方无裁剪的卡片不一致），现已覆盖连接页、设置分组、节点／日志等列表卡与组网设备行，边框完整。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.119-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.119-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.119-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
