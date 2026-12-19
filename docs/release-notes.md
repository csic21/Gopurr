Gopurr 0.6.133 为 Linux x86_64 提供和其他桌面平台共用的 NSH 界面。

- 解压 Linux 压缩包，运行 linux/gopurr。需要 GTK 4.14 或更高版本，文件选择器使用 kdialog 或 zenity。
- 支持 Plasma 6 和 GNOME 系统代理、托盘、开机启动，以及可选的 systemd TUN 服务。配置步骤见压缩包内 README.md。
- 在「规则 → 应用分流」选择桌面应用或手动指定可执行文件。共享启动器和动态挂载的应用可能需要单独配置。
- Linux 接入 NSH 签名更新接口。未配置发布公钥时请手动更新。其他平台继续使用原有签名更新流程。
