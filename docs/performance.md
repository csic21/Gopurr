# 性能测量与第一轮优化

2026-11-03，macOS / Apple M4 / arm64，Go 1.27.3，启用 `with_gvisor`。使用合成规则和连接数据，未使用真实订阅或修改系统代理。数据为单机短时微基准的近似值，不代表整机能耗、常驻内存或竞品对比结果。MB / KB 使用十进制单位。

## 本机结果

| 操作 | 优化前 | 优化后 | 测量范围 |
| --- | --- | --- | --- |
| 10 万规则，配置未变，跨采样周期读取概览 DNS／嗅探状态 | 约 298 ms、373.6 MB 分配 | 约 0.0004 ms、768 B 分配 | 优化前缓存到期重新合成和解析 YAML；优化后仍命中相同配置版本 |
| 1 万连接，仅获取数量 | 约 10.9 ms、22.6 MB 分配 | 约 0.0012 ms、2.2 KB 分配 | 控制器客户端请求及 JSON 解析；不含服务端扫描、编码或操作系统传输 |
| 1 万连接，相同快照、相同关键词的重复筛选 | 约 8.6 ms、6.9 MB 分配 | 约 9 ns、0 B 分配 | 优化后直接复用已筛选结果；初次建立搜索索引及关键词变化另计 |
| macOS 完整系统代理状态读取 | 约 128.6 ms、215 KB Go 分配 | 约 0.57 ms、12.4 KB Go 分配 | 优化前为 1 次 route 和 7 次 networksetup；优化后为只读系统框架调用；不含子进程／原生框架的内存 |

概览的首次配置编译仍需处理完整 YAML，现于后台完成。规则数或连接数本身未减少，原生界面的采样频率也没有用来替代故障保护。系统代理健康检查保持原来的频率与恢复策略，节省的是每次观察启动子进程的工作。

## 缓存及并发边界

- 概览签名包括全局覆写、本地配置、活动订阅、存储实例与提交版本。缓存有效时每秒最多检查一次订阅文件元数据；显式刷新和来源变更立即检查。后台编译结果发布前重新检查来源，过期结果丢弃；编辑器和开关操作仍读取当前配置。
- 桌面与远程 Web 的连接列表共享最多两秒的不可变快照。并发读者共用一次请求，单个读者取消不会中断其他读者；断开连接或控制器重连使快照失效，跨失效的旧响应不能发布。
- 新 `/gopurr/connections/count` 接口仅返回数量，受现有控制器令牌保护。内核仍需遍历连接，工作量是 O(N)，但不再生成或传输完整连接详情。旧服务返回 403／404 时回退到原接口，不将认证失败或其他服务错误当成缺少能力。
- 节点切换串行执行，窗口连续操作只保留最后一项等待请求。旧连接清理最多同时执行 8 项，总预算为 10 秒，范围限定为操作前快照中经过该策略组的连接；不会对其他策略组执行全量断开。超时取消进行中的请求并报告未清理数量，避免失去响应的内核长时间阻塞后续切换或退出。
- 配置指纹描述内核实际接受的完整应用 payload，不能仅凭磁盘文件推断。只有指纹相同且本地代理／TUN 状态验证通过才省略重载；部分配置修改会清除指纹，显式手动重载始终执行。旧服务不需要强制升级，缺少指纹时保持原有重载行为。
- macOS 原生观察保留未启用协议的服务器及端口，同时读取 PAC、自动发现、绕过规则与网络服务名称。系统框架不可加载时回退到原命令路径；系统状态读取错误仍向调用方报告。

## 复现

使用 Makefile 的仓库内缓存：

```sh
export GOPATH="$PWD/.cache/go" GOMODCACHE="$PWD/.cache/mod" GOCACHE="$PWD/.cache/build"
export GOTOOLCHAIN=go1.27.3 GOFLAGS=-tags=with_gvisor
rtk go test ./internal/app ./internal/kernel -run '^$' \
  -bench 'Benchmark(OverviewFeaturesUnchanged|ConnectionSearchUnchanged10K|ConnectionCount)$' \
  -benchtime=250ms -benchmem -count=1
```

macOS 的以下检查只读当前机器的代理设置，比较原生 API 与原命令路径的完整字段。它默认不参与普通测试，不进行授权或设置写入：

```sh
GOPURR_TEST_PROXY_OBSERVE=1 rtk go test ./internal/sysproxy \
  -run '^TestNativeProxyObserver' \
  -bench 'Benchmark(Native|Command)ProxyObservation$' \
  -benchtime=250ms -benchmem -count=1
```

普通回归和 UI 渲染使用临时本地 HTTP 服务、Unix socket 和假系统代理。新增并发检测可用：

```sh
rtk go test -race ./internal/kernel -count=1
rtk go test -race ./internal/app \
  -run 'Test(FeatureCacheTracksProfileRefreshOverridesAndExternalEdits|OverviewFeatureComputationRejectsStaleSource|ConnectionPageDoesNotWaitForController|ProxyCleanupHasBoundedConcurrencyAndKeepsOtherGroups|ProxySelectionIncludesRadioWhitespaceAndLatency)$' \
  -count=1
```

后续整机对照应使用相同平台、内核版本、配置与网络负载，分别记录前台、关窗、轻量模式和远程 Web 活跃时的 CPU、进程树内存、唤醒次数及能耗；用长连接验证配置变更期间的连接存活率。当前微基准不能证明优于 Clash Verge Rev 或 FlClash。

## 2026-11-05：轻量模式与原生内存泄漏

排查长期运行的 macOS 进程时，窗口与绘图视图对象已释放，但 `heap -s` 仍显示约 6.5 万个 `__NSArrayReverseEnumerator`，且后台继续增加。健康检查每两秒调用一次只读系统代理观察器；SystemConfiguration 内部创建的 Objective-C 临时对象需要自动释放池，仅对公开的 Core Foundation 对象调用 `CFRelease` 不足以释放这些临时对象。后台 Go 线程没有 AppKit 事件循环提供的自动释放池，Go GC 也无法回收这部分内存。

修复为每次观察固定当前 OS 线程、建立并排空自动释放池，然后解除线程绑定。健康检查频率、读取字段、代理写入及故障恢复策略均不变。

原生堆对照使用同一进程内预热 100 次、再读取 1000 次的方式，并在采样前回收 Go 堆：

| 实现 | 预热后的临时枚举器 | 再读取 1000 次后 |
| --- | ---: | ---: |
| 修复前 | 101 | 1101 |
| 修复后 | 0 | 0 |

`TestNativeProxyObserverReleasesTemporaryObjects` 覆盖此回归，使用 macOS 自带的 `/usr/bin/heap` 统计原生对象，沿用上面的 `GOPURR_TEST_PROXY_OBSERVE=1` 只读检查命令；普通测试默认跳过。该检查不依赖 Go 堆分配数量来判断原生内存是否泄漏。

另用原生窗口测试的临时数据目录、假控制器及假系统代理命令测量三轮打开／轻量释放，`vmmap -summary` 的 Physical footprint 如下（单位为工具报告的 M，仅统计测试应用进程，不含真实代理内核）：

| 轮次 | 窗口打开 | 轻量释放后 |
| --- | ---: | ---: |
| 1 | 133.6 | 64.7 |
| 2 | 133.6 | 64.8 |
| 3 | 134.7 | 66.2 |

首个窗口创建前约 19.9 M，释放后的 Go 存活堆约 2.7–3.8 MiB。窗口释放确实有效，但进程级字体、原生框架和图形驱动缓存仍可保留；这些数据不是实际订阅环境的内存目标，也不能把整个长期进程的剩余占用全部归因于此次泄漏。已运行的旧进程需要重启以使用修复并释放之前积累的原生对象。

## 2026-12-09：真轻量模式（前台退出 + 后端常驻接管）

对真实订阅环境（239 节点、TUN gvisor、组网与远程 Web 均开启）用 `footprint` 复核三进程：前台 102 MB、Go 后端 88 MB（其中 Untagged 脏页 80 MB，即 Go 堆高水位未归还）、root 内核 RSS 约 111 MB，合计约 280 MB。此前的轻量模式只释放前台视图（后端与内核不变），且有草稿时会静默不释放；Windows 宿主则只隐藏窗口、从不卸载视图。

macOS 真轻量改为进程级交接：轻量到期后前台通过 `host.detach` 把托盘与父进程监督交给后端、随后退出进程；远程 Web、组网、共享剪贴板本来就住在后端，不受影响；全局快捷键改为后端用 Carbon 注册（此前原生模式下无人注册，属断链）；后端把 socket 与令牌写入数据目录的 `native-session.json`（0600），新前台启动时优先认领同一后端（`host.attached` 校验归属，僵死进程按僵尸状态判死）。后端与内核启动时设置 Go 软内存上限（默认 96 / 192 MiB，`GOPURR_BACKEND_MEM_LIMIT_MB` / `GOPURR_CORE_MEM_LIMIT_MB` 可调可关），detach 时强制归还堆页。

隔离实测（临时数据目录、真实前端包）：空配置时前台打开约 80 MB、后端约 17 MB；轻量后前台退出、后端存活并接管托盘， footprint 约 53 MB（托管托盘引入 AppKit 约 +36 MB，真实后端因剪贴板已加载 AppKit，增量通常更小）；重新打开前台认领同一后端 PID，关闭后后端正常退出并清理会话文件。真实订阅下的上限收益需在部署后以相同负载复测：空配置下堆增长不足以区分上限开关，因此不宣称具体节省数值。Windows 的前台退出与认领、二期再按同一协议补齐，内存上限已在 Windows 后端生效。

> 0.6.112 修正：上述进程级交接在实机上不稳定（托盘图标在交接后消失、重新打开闪断），已改回单进程轻量——前台进程常驻并独占托盘，只释放视图；按「2026-11-05」一节的实测，释放后前台 footprint 约 65 MB，后端与内核的软内存上限仍保留并在释放时归还堆页。以约 65 MB 的常驻换取托盘与重连路径的确定性，不再做双进程所有权交接。旧版遗留的 detached 后端靠会话记录在首次启动新版时按版本退役（桥接层 `retireRecordedBackend`）。
