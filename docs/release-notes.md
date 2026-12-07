Gopurr 0.6.93 让共享剪贴板可以直接把文件粘贴进聊天应用和 Google／ChatGPT 等网页输入框，并合入第三批性能优化。

- macOS 复制文件后写入标准文件 URL，聊天应用、浏览器和访达都能识别为真实附件，不再粘贴成上次复制的文本或图片；Windows 同步补上文件拖放的复制语义。
- 25 MiB 以内的文件自动暂存到系统剪贴板，可直接粘贴；更大的文件首次粘贴或「保存到下载」时才流式拉取，完成后升级为真实文件路径。单文件上限为 500 MiB。
- 远程 Web 控制台支持 gzip、弱 ETag／304 和增量日志游标，并减少轮询与列表重绘。
- macOS 系统代理复用系统配置会话，不再反复启动 `networksetup`／`route`；应用发现改为纯 Go 解析 plist 与快捷方式，不再依赖 `plutil`／PowerShell。
- 内核状态、YAML 提取、日志轮转和组网 UDP 转发均有明显加速，十万条规则下的运行时配置读取约从 60 ms 降到 2.2 ms。
- 修正 Windows 内核状态缓存在配置文件原子替换后可能返回旧 PID 的问题。

下载：

- macOS 12 及以上 Apple Silicon：`gopurr-0.6.93-arm64.dmg`。
- Windows 10 1809 及以上／Windows 11 x64：`gopurr-setup-0.6.93-amd64.exe`。
- Android 9 及以上 ARM64：`gopurr-0.6.93-android-arm64-v8a.apk`。
- Android x86_64：`gopurr-0.6.93-android-x86_64.apk`。

也可在应用内检查更新。

发布包暂未配置 Apple Developer ID／公证及 Windows Authenticode 证书，系统可能提示无法验证开发者。请从本仓库下载，并通过 SHA256SUMS 核对文件。Android 正式 APK 沿用固定证书，可覆盖已有正式版本。
