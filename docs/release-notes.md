Gopurr 0.6.122 修复移动端深色卡片顶边出现双线的问题。

- 双线修复：卡片表面阴影的内高光改为柔和过渡（模糊半径 0 → 2），不再在 Android 上沿边框内侧形成一条平行的内弧线；连接页流量卡等 Panel、分组卡与列表卡一并生效。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.122-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.122-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.122-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
