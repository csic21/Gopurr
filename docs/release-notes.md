Gopurr 0.6.118 新增 MCP 工具接口与节点自动回退，并修复桌面标签居中。

- MCP 接口：`Gopurr --mcp` 以标准 MCP stdio 服务暴露状态、节点与模式切换、测速、系统代理/TUN、连接、日志与配置等 15 个工具；桌面端通过数据目录内 0600 私有桥接通道完整控制，未运行时直连内核控制 socket。
- 节点自动回退：设置中可选默认关闭；手动策略组当前节点连续不可达时自动回退到上一个测通的节点，全部不可用时保持选择不误切。
- 标签居中修复：概览与代理页头模式选择在实机上间距不齐、文字贴边且选中项下沉，现统一最小宽、双向居中并固定行高。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.118-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.118-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.118-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
