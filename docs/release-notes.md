Gopurr 0.6.125 将桌面概览流量图换成官方 NSH Plot 组件绘制，并修复 macOS 应用图标打包。

- 流量图：内部实现换成官方 Plot 组件，曲线滑动由原生动画驱动，悬停读数补齐键盘操作与读屏支持；界面外观与原来自绘版本保持一致。
- macOS 安装包：应用图标改用系统工具打包，活动监视器等位置的小图标不再出现彩色噪点。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.125-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.125-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.125-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
