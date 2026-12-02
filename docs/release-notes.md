Gopurr 0.6.77 升级原生界面运行时至 NSH 0.8.0，优化桌面更新重启时的网络连续性，并修复手机端内置组网掉线自愈问题。

- 原生运行时升级至 NSH 0.8.0（`9a8afff`）：精简 Windows Rust 依赖并带来托盘 GPU 缓存释放、局部脏矩形重绘、Android 离屏 FBO 裁剪及跨平台列表与样式性能提升，修复新版本弹窗自动聚焦环并同步更新桌面与移动 UI 测试。
- 桌面更新重启不断连：已安装系统服务（macOS / Windows）在点击更新重启期间继续运行，系统代理通过单所有者 30 秒限时租约安全移交给新启动进程，避免新旧守护进程互抢或残留。
- 手机（Android）组网自愈：修复 Wi-Fi 与移动网络切换时旧网络 `onLost` 竞态误清绑定，在切网、VPN 状态变化与休眠唤醒后防抖重绑内置 `tsnet` 并同步刷新路由，同时支持仅组网（`meshOnly`）隧道被系统回收后自动重连。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.77-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.77-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.77-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.77-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
