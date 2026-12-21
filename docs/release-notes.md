Gopurr 0.6.138 修复 macOS 程序坞出现两个图标且其中一个点击无法弹出界面的问题。

- 原生 AppKit 宿主在单实例预检通过后先向 LaunchServices 签到并认领程序坞启动身份，再启动 Go 桌面后台，避免子进程抢占启动票据。
- Go 桌面后台激活策略调整为 `NSApplicationActivationPolicyProhibited`（纯后台 `BackgroundOnly`），程序坞只保留唯一图标，点击即可正常弹出主窗口。
