Gopurr 0.6.116 修复 macOS 桌面后端因系统语言查询跨线程操作自动释放池而段错误、界面反复提示桌面服务退出的问题。

- 稳定性修复：系统语言查询固定在同一 OS 线程执行 CoreFoundation 调用，组网状态刷新等后台任务经本地化的调用不再触发崩溃。
- 诊断改进：后端进程的 stderr 与退出原因写入数据目录的 `backend-stderr.log`，崩溃堆栈可追溯。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.116-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.116-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.116-android-arm64-v8a.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
