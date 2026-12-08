Gopurr 0.6.100 合并发布 0.6.97–0.6.99 的共享剪贴板诊断与传输强化修复，并将 Android 安装包收敛为 `arm64-v8a` 单架构发布。

- 新增共享剪贴板持久化轮转日志（`<dir>/clipboard.log`，仅记录元数据与错误原因、不记录剪贴板正文），按写入开关文件以免长时间占用句柄影响清理，并将发送/接收失败、协议版本不匹配与本地文件校验跳过原因同步显示到界面。
- 修复文件直推发送前未预检可读性导致接收端建目录后即中断的问题；移除自动同步 60 秒硬超时，并给启动时组网剪贴板权限恢复增加指数退避重试。
- macOS 剪贴板图片对未压缩 ≤64 MiB 的位图改写无压缩 TIFF，提升编码速度与聊天窗口粘贴兼容性。
- 修复桌面本地 RPC 请求落在 512 字节缓冲区边界时，尾部换行符被误判为断连而弹出 `context canceled` 的问题。
- Android 安装包仅提供 `arm64-v8a`（不再构建或分发 `x86_64` APK），并加速全平台构建与发布验证流水线。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.100-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.100-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.100-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
