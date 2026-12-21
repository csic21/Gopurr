Gopurr 0.6.141 将桌面端更新统一切换为 NSH 官方 `nsh/updater`，并清理 mygo 更新链路。

- macOS、Windows、Linux 正式包内嵌 `nsh/assets/nsh-updater.json`，由 NSH 官方 updater 完成检查、下载、验签、退出或重启替换。
- Release 发布任务用官方 `nsh update-manifest` 生成桌面三端共用的 `latest.json` 与 `latest.json.sig`，并在发布前校验签名、平台条目、URL、大小和 SHA-256。
- 移除 `mygo.json`、旧 `update-*.json` 清单、Go 定制更新器和旧 mygo linker 配置；版本号、更新公钥与仓库统一以 `native/ui/nsh.json` 为准。
- macOS/Windows 原生宿主补齐更新重启与退出钩子，正确替换应用、恢复窗口并保留订阅与设置。
- Android 继续使用独立的 `update-android.json` 与系统 `PackageInstaller` 安装流程，保留 ABI、版本号、SHA-256、同签名证书校验与用户确认。

迁移说明：0.6.140 及更早版本（包括此前停留在旧 macOS 通道的 0.6.136–0.6.138）需要一次性手动安装 0.6.141 才能接入 NSH 更新通道；macOS 12/13 用户请继续停留在 0.6.135，不要手动安装要求 macOS 14 的新包。
