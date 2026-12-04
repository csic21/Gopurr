Gopurr 0.6.81 改进 Android 端「共享剪贴板」的后台接收：电脑复制的文本或图片会优先直接写入手机系统剪贴板，免去每次点通知；被系统拦截时仍保留隐私通知一键复制。

- 后台直写：Android 收到推送后先通过新增的 `clipboard.peek` 非破坏性读取并尝试写入系统剪贴板，同时保留 60 秒内存令牌；系统拦截时显示隐藏正文的静默通知，点击正文或「复制到剪贴板」即可兜底消费。
- 权限引导：开启共享剪贴板时主动引导忽略电池优化与通知权限，并新增「应用权限（剪贴板与后台）」入口，方便部分国产 ROM 放行后台运行与剪贴板访问。
- 安全与生命周期：继续过滤系统标记的敏感内容、不保存剪贴板历史；`clipboard.peek` 不会消费令牌，错误令牌也不会清除其他待处理内容，点击消费、忽略或 60 秒超时后立即清除内存载荷。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.81-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.81-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.81-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.81-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
