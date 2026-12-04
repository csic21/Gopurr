Gopurr 0.6.84 完善 Android 端「共享剪贴板」的后台双向同步：在允许后台读取剪贴板的系统上，手机新复制的文本或图片会自动发送到组网设备，无需切回 Gopurr。

- 后台自动发送：共享剪贴板运行期间注册系统剪贴板变化监听，150ms 防抖后自动广播非敏感内容；应用自己写入的剪贴板内容会短暂抑制监听并按内容哈希去重，避免回环。
- 兼容受限系统：若 Android 或厂商 ROM 禁止后台读取剪贴板，可继续通过划词「发送到组网」、系统「分享」、快捷设置磁贴、通知栏按钮或切回 Gopurr 前台完成发送。
- 安全与隐私：继续过滤系统标记的敏感内容，不保留剪贴板历史；发送失败时恢复去重状态以允许后续重试。
- 稳定性：修正配置事务回滚测试的跨平台收尾等待，确保 Windows 发布门禁与 macOS 行为一致。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.84-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.84-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.84-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.84-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
