Gopurr 0.6.105 大幅缩小 macOS 安装包。

- macOS 界面主程序不再重复携带代理引擎，后端 `gopurr-desktop` 仍是唯一的引擎实例。
- macOS 产物同时去除调试符号，安装后的应用约 162 MB，更新归档约 66 MB。
- 代理、订阅、规则、组网、TUN、系统代理、托盘和应用内更新的行为不变。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.105-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.105-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.105-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
