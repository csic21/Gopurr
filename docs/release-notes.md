Gopurr 0.6.120 收敛桌面与移动的界面基础层：共享原语与颜色只保留一份，配色进入 NSH token 体系，并新增防回退门禁。无功能变化。

- 基础层统一：此前桌面与移动各维护一套 UI 组件，同名实现容易数值漂移（边框档位、阴影、分段控件颜色各写一份）。现统一到共享基础层，两端只保留各自的密度与页面结构。
- 配色 token 化：调色板仍以 Go 为唯一来源，构建时生成 NSH 的 `theme.json` token，浅色／深色随系统原生切换。
- 移动端细节：触控目标按 Android 规范提升到 48dp；策略组「自动选择」的中文名两端统一。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.120-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.120-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.120-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
