Gopurr 0.6.92 修复桌面代理页把正常测速结果显示成「超时」的问题。节点连接本身没有中断，问题出在界面读取延迟结果的字段不一致。

- 桌面代理页现在按内核返回的节点名读取延迟值，单节点测速和批量测速都会显示实际毫秒数。
- 测速目标、超时、并发、订阅节点和代理连接逻辑均未改变；Android 移动端使用独立的测速接口，不受影响。
- 补充真实返回结构的回归测试和界面 fixture，避免成功结果再次被换算成「超时」。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.92-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.92-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.92-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.92-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
