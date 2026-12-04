Gopurr 0.6.78 新增基于内置 Tailscale 组网的 macOS / Windows / Android 跨平台端到端加密「共享剪贴板」，支持纯文本与图片、零历史留存与按设备独立同步方向控制，并同步完善项目与协议文档。

- 跨平台端到端加密「共享剪贴板」：仅经由内置组网保留端口 `41690/tcp` 在已配对的 Gopurr 设备间直连（不暴露至本机回环或局域网），默认关闭、收发双方均须开启并完成 6 位一次性配对码与 6 位 SAS 安全校验码核对。
- 纯文本 + 图片与按设备方向控制：支持 UTF-8 文本（≤ 1 MiB）与标准化 PNG 图片（≤ 10 MiB），每台已配对设备可直接切换「双向同步 / 仅发给它 / 仅接收它 / 暂停」并随时解除信任；自动跳过密码管理器敏感条目，不保留剪贴板历史且使用后立即清零内存明文。
- Android 隐私接收与分享发送：支持应用内发送当前剪贴板或从系统「分享 → Gopurr」发送文本/图片；后台推送通过隐藏正文的 `VISIBILITY_PRIVATE` 隐私通知提供一键复制与 60 秒自动销毁。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.78-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.78-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.78-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.78-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
