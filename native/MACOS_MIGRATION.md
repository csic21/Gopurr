# macOS NSH 迁移与验收

> 历史验收记录。自定义宿主已删除，当前构建见 [README](README.md)。

日期：2026-11-25（基线验收）；当前工作区原生界面运行时已升级到 **NSH 0.12.0（`7b4d3a7`）**。以下描述当前工作区及本地隔离验收，不表示已上传或发布新的 GitHub 正式版本。

## 正式入口

`make bundle` 和 `scripts/release -platform darwin/arm64` 使用 NSH / 原生 AppKit（Rust `native/macos` + `nsh-platform-macos`）八页窗口，后台沿用现有菜单栏状态同步、快捷键、独立内核、特权服务和恢复事务。（注：Windows 正式发布现已同步切换至 NSH，见 [Windows 验收记录](WINDOWS_MIGRATION.md)。）

正式应用为 `bin/darwin-arm64/Gopurr.app`，保留 `io.github.gopurr.app`、`Contents/MacOS/Gopurr` 和 macOS 14.0 部署下限。独立预览 `make native-bundle` 生成 `bin/native/Gopurr.app`（显示名与正式包统一为 Gopurr），但仍使用独立身份 `io.github.gopurr.native` 与数据目录 `Application Support/Gopurr Native`，不与正式数据混用。

原 Mac Catalyst 宿主与 `libgopurr.a` 桌面桥已退役：macOS 前端不再嵌入第二个 Go 运行时，而是由 Rust 宿主直接管理私有认证 Unix socket 并拉起 `Contents/Resources/gopurr-desktop`。`gopurr-desktop` 使用 Go linker 的 `-s -w` 去除调试符号，发布打包器依赖的 build info 与 `-ldflags` 仍保留。

## 旧数据接管

正式包继续使用 `~/Library/Application Support/Gopurr/`，保持原始 schema、订阅凭据与文件来源路径；提供器和内核缓存也留在原处。避免搬动目录造成绝对路径、恢复记录或组网身份失效。默认目录使用与旧版相同的单实例锁，原生后台另有按目录的 OS 文件锁。

首次加载模型之前，将下列持久状态原样备份到 `migration-nsh-v1/`：

- `prefs.json`、`overrides.json`（包含规则与模板库）、`local.yaml`。
- `profiles.json` 和 `profiles/` 中的订阅与凭据。
- `remote.json`、`mesh.json`、`tailnet/` 中的访问设置与组网身份。
- `sysproxy.json`、`sysproxy-recovery.json` 恢复记录。

目录权限为 0700、文件为 0600；清单记录来源目录和每个文件的 SHA-256。所有文件写入完成后原子提交整个快照。JSON 损坏、符号链接或非普通文件会使首次接管失败，保持原数据并允许修复后重试。重启不会覆盖初始快照。运行 socket、日志和临时文件不进入快照。

正式目录不会自动合并独立预览目录，避免覆盖两个版本各自的订阅和偏好。`GOPURR_NATIVE_HOME`、`GOPURR_HOME` 与 `--gopurr-home` 可显式选择隔离目录，更新重启通过参数保留所选目录。

## 更新链路

更新信任位于 `native/ui/nsh.json` 的 `updater`，私钥继续使用既有 `MYGO_UPDATER_PRIVATE_KEY`（历史名称因 Secret 不可导出而保留）。正式包输出完整 `.app` 的 NSH 归档 `Gopurr-<version>-macos-aarch64.tar.gz` 和内嵌的 `nsh/assets/nsh-updater.json`；Release 发布任务用官方 `nsh update-manifest` 生成统一的 `latest.json` / `latest.json.sig`，并基于上一版本归档生成差分补丁。旧版更新清单和 Go 更新器已移除，0.6.140 及更早版本需要一次性手动安装新版本才能接入；macOS 12/13 客户端不能运行要求 macOS 14 的新包，应停留在 0.6.135。

Rust 宿主在正常退出或收到 `desktop.window.restart` 后先通过 `host.shutdown` 让 Go 后台恢复系统代理并释放资源，随后在进程退出前调用 `nsh_core::restart::run_at_exit()`，由 NSH 官方 `nsh-updater` 替换完整应用并通过 `spawn_after_exit()` 经 LaunchServices 启动新宿主；`.relaunch-show` 保证更新重启后窗口可见。后台 socket、认证文件与旧 PID 参数不会传给新宿主。仅显式的数据目录参数保留。暂缓重启时继续运行当前版本，普通退出也允许已准备的更新完成替换。

正式构建器验证应用身份、数据位置、版本、原公钥、更新入口、最低系统版本、桌面字节码、原生 macOS 14.0 AppKit Rust 可执行文件及完整代码签名，拒绝把旧 Go 界面、已退役的 Catalyst 宿主、手机界面或独立预览当成迁移包。应用包每次在空的临时目录内构建，成功后替换构建产物，避免遗留旧可执行文件和资源。

## 本地验证

已通过：

- 完整 Go 回归：852 项测试通过。
- NSH 类型检查与 40 项交互测试通过。
- 真实宿主连续升级：旧版更新器测试应用 `0.0.0 → NSH 0.0.1 → NSH 0.0.2`，最终退出竞争保护版本连续三轮通过完整下载、验签、替换与重新启动。
- 更新过程保留活跃订阅、来源凭据、节点文件、外观和语言；初始迁移快照在第二次升级后保持不变。
- 错误签名被拒绝，已安装宿主版本保持不变，随后可重试成功。
- 正式身份应用包及其完整签名归档通过校验；本地 DMG 完整性验证通过，并只读挂载检查包内应用身份、代码签名、版本和 Applications 安装链接。
- 正式后台的真实内核、本地代理流量、八页、无效配置回滚、备份和正常退出验收通过，未请求系统网络变更。
- 迁移失败后没有半成品快照，修复数据后可重试；正式包双清单与旧归档命名验证通过。
- 八页明暗截图重新渲染，覆盖 1060×720 与 840×560；最小窗口系统代理、TUN、DNS 和嗅探控制可见。

当前发布验收不再使用旧更新器。macOS 构建任务用 `scripts/package-native-update -production` 校验正式身份、NSH 能力、`nsh-updater.json` 和完整代码签名，然后通过 `cargo run --example verify_update` 调用真实 `nsh-updater` 把发布归档安装到一次性应用副本，验证替换后的版本与代码签名。Windows 的 `TestWindowsNativeMigrationRoundtrip` 也用同一官方安装路径验证归档布局、宿主重启与旧数据保留。它们不会操作用户已安装应用、真实订阅或系统代理，也不会读取正式私钥。

```sh
work="$(mktemp -d)"
ditto bin/darwin-arm64/Gopurr.app "$work/Gopurr.app"
CARGO_TARGET_DIR="$PWD/.cache/cargo-target-macos" cargo run --locked --release \
  --manifest-path native/macos/Cargo.toml --example verify_update -- \
  "$work/Gopurr.app" dist/darwin-arm64/Gopurr-<version>-macos-aarch64.tar.gz
```

Release 工作流在构建任务运行上述官方 updater 安装检查；发布任务用 NSH CLI 生成并签名 `latest.json` 与差分补丁后，由 `scripts/verify-update` 校验签名、平台条目、URL、大小和 SHA-256；任一检查失败即不发布。新的线上切换必须使用高于既有正式版的新 tag，现有公开版本不会被覆盖。本地测试没有使用生产私钥完成签名或运行远程发布任务。

Apple Developer ID / 公证仍沿用项目现状，未由本次迁移新增；Ad hoc 代码签名校验与 Ed25519 更新验签均不能替代 Apple 公证。macOS 14.0 的部署目标已检查；真实管理员授权、外部账号登录仍需按对应平台操作验收。
