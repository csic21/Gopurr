Gopurr 0.6.124 降低桌面端后台空闲唤醒，并调整 Android VPN 常驻通知版式。

- 能耗：窗口失焦时刷新退避到 10 秒、隐藏时停掉 UI 定时器；界面隐藏时流量与日志流断开驻留，恢复时立即重连；内核健康检查连续健康后从 2 秒退避到 10 秒（失败立即回快频）；各维护循环统一对齐到整周期边界等待，唤醒时刻重合以便系统合并。
- Android 通知：上下行速率各占整行（箭头加「下载／上传」标签），累计字节降为次行；「发剪贴板」与断开按钮移到速率区下方的动作行，窄屏与大字体下速率不再被挤压。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.124-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.124-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.124-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
