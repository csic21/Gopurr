Gopurr 0.6.88 集中优化大配置与高频操作下的响应速度：代理列表、订阅检查、组网状态和 macOS 宿主桥不再重复扫描或串行等待，界面保持可操作。

- 代理列表：分组与延迟排序一次计算，连续测速结果合并刷新；测速或订阅下载时菜单与其他请求不再排在同一个串行队列后面。
- 概览与控制台：通过轻量计数接口读取节点与规则数量；内核暂时无响应时显示最近的存活状态和离线分组预览，不阻塞界面。
- 配置与组网：缓存订阅节点数量，复用规则校验的目标集合；组网状态跳过 JSON 往返，未变化的访问记录不再重复写盘。
- 本次不改变订阅、节点、组网和更新设置，界面外观与 Android 功能保持不变。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.88-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.88-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.88-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.88-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
