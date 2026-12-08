Gopurr 0.6.96 从头重写跨设备共享剪贴板与文件共享，完整支持文本图片直传、多文件／目录复制粘贴以及聊天窗口与 Chrome 直接粘贴传图。

- 移除阻塞式延迟文件承诺，所有内容在本地完成 SHA-256 校验与原子落盘后再写入系统剪贴板，粘贴零卡顿。
- 优化聊天窗口（微信／企业微信／Telegram／Slack 等）与 Chrome 粘贴传图：macOS 写入 `public.png` + `public.tiff`（支持高分 Retina 原始 TIFF 截图与微信 `.pic` 回退），Windows 写入 `PNG` + `CF_DIBV5` + 白底合成 `CF_DIB`（保留透明通道、告别黑底），避免重复传图。
- 支持单文件、多文件、目录与 0 字节文件复制粘贴（上限 256 项／500 MiB），≤25 MiB 单连接直推、大文件后台拉取且不覆盖当前剪贴板；缓存引入 LRU 与引用计数，不再误删上传中的文件。
- 修复组网切换网络／重连后剪贴板通道静默失效，以及复制远端 API Token 触发跨设备广播的问题。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.96-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.96-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.96-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.96-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
