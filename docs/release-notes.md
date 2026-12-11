Gopurr 0.6.128 新增订阅文件导出。

- 桌面端：订阅行「导出…」一键保存；订阅设置弹窗常驻「导出 YAML…」，「查看导出内容」预览与实际文件一致；聚合配置同样可导出。
- Android：订阅 ⋯ 菜单新增「导出配置」，经系统保存对话框写出 YAML。
- 导出文件包含该订阅的本地自建节点、修改、额外规则、模板与单订阅覆写；不包含全局覆写与应用分流，也不写入本机端口、TUN 或控制器信息，可直接导入其他 Mihomo 客户端。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.128-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.128-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.128-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
