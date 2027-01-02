Gopurr 0.6.158 进一步优化三端安装包体积、内存占用、后台唤醒频率、CI 构建缓存与桌面端交互细节。

- **Windows 极简启动器与更小更新包**：新增纯标准库 `Gopurr.exe`（`cmd/gopurr-launcher`，不含 mihomo/gvisor），交互启动拉起 `GopurrUI.exe` 后立即退出，不再常驻多余 Go 进程；更新包中仅保留一份完整后端二进制，显著减小 `windows-x86_64.tar.gz` 体积并加速打包与差量生成。
- **macOS 体积减重与并行压缩**：`Contents/Resources/gopurr-desktop` 改为指向 `nsh/assets/gopurr-desktop` 的相对符号链接（`.app` 从 ~192 MB 降至 113 MB，更新归档从 98.3 MB 降至约 56 MB，约 -43%）；macOS 与 Windows 打包器统一切换为 `pgzip` 并行压缩。
- **CI/发布流水线加速**：补齐 Linux 发布流程 `.cache/mod`、`.cache/build` 与 NSH SDK 缓存；升级 Go 编译缓存键并修复 macOS/Windows 预热标记，并发编译 Windows 图标工具。
- **真实轻量模式与事件直推**：隐藏窗口超过设定延迟且无未保存草稿时真正卸载窗口树以释放界面内存；`--stdio` 新增可选 `host.events.subscribe` 服务端直推帧（保留 `host.events` 兼容），兜底托盘检测与父进程存活轮询降频至 `8s` / `5s`。
- **桌面端交互与主题修复**：恢复 Windows 弹窗 `Esc` 与点击遮罩关闭；移除浅/深色双分支整树重建；活动订阅卡改为 3px 内缩圆角高亮条；设置页按平台显示正确文案（访达 / 资源管理器 / 文件管理器与 `Cmd`/`Ctrl+Shift+G`），隐藏暂不支持的 Dock 切换与 Linux 全局快捷键入口，并将轻量模式延迟选项改为 `30 秒` / `60 秒` / `5 分钟`。
- 从 0.6.157 升级时，桌面端仍优先下载差分补丁；本地文件不一致或补丁校验失败时自动回退完整包。
- 更新仍需退出或重启后生效。
