Gopurr 0.6.115 将界面运行时升级至 NSH 0.9.0，并把 CI 官方 action 升级至 Node 24 运行时。

- 运行时升级：组件宿主挂载/清空改为线性时间，5 万行级大列表懒滚动不再随总行数变慢，节点、规则、连接等大数据量页面切换与清空更跟手；新增 shared element transitions 与 Tailwind container queries。macOS/iOS/Android 在应用隐藏或内存压力时主动释放未使用的解码图片缓存。
- CI 升级：checkout、setup-go、cache、upload/download-artifact 升至各自的 Node 24 大版本，消除 Node 20 弃用警告。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.115-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.115-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.115-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
