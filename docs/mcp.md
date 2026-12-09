# AI 工具接口（MCP）与节点自动回退

## MCP 服务

Gopurr 内置 [Model Context Protocol](https://modelcontextprotocol.io/) 服务，让 AI 助手（Claude、Cursor 等）通过标准 `tools/call` 操作常用功能：查看状态、策略组与节点、切换节点与路由模式、测速、系统代理/TUN 开关、连接列表与断开、日志、配置重载，以及自动回退设置。

### 启用与启动

1. 在 Gopurr「设置 → 网络」打开 **AI 工具接口（MCP）** 开关（默认关闭）。开启后，桌面应用会在数据目录内监听一个私有本机通道（`mcp.sock` + 0600 的 `mcp.json` 发现文件），不开放任何网络端口。
2. 在 AI 客户端的 MCP 配置中加入 Gopurr 可执行文件并传入 `--mcp`（stdio 传输）：

```json
{
  "mcpServers": {
    "gopurr": {
      "command": "/Applications/Gopurr.app/Contents/Resources/gopurr-desktop",
      "args": ["--mcp"]
    }
  }
}
```

各平台二进制位置：

| 平台 | 路径 |
| --- | --- |
| macOS | `/Applications/Gopurr.app/Contents/Resources/gopurr-desktop` |
| Windows | `<安装目录>\gopurr-desktop.exe` |
| 开发构建 | 在仓库根目录执行 `go run . --mcp` |

Claude Code 也可以：`claude mcp add gopurr -- <上面的路径> --mcp`。若数据目录不在默认位置，给 `--mcp` 增加 `--home <数据目录>`（或在客户端环境中设置 `GOPURR_HOME`）。

### 两种后端

stdio 服务按调用依次尝试两个后端，客户端无需关心切换：

- **桌面桥接（完整功能）**：Gopurr 运行时经私有 socket 调用应用模型。`set_system_proxy`、`set_tun`（可能触发系统管理员授权）、`reload_kernel`、`list_profiles` 仅此路径可用。开关关闭时桥接不监听，stdio 自动回退到下一档。
- **内核直连（离线可用）**：桌面未运行时，MCP 直接通过数据目录的 `core.sock`/`core.secret` 操作正在运行的内核（或已安装的系统服务内核），支持状态、策略组、切换节点、模式、测速、连接与日志。系统代理/TUN 工具会明确返回“需要启动 Gopurr 桌面端”。

### 工具列表

| 工具 | 类型 | 说明 |
| --- | --- | --- |
| `get_status` | 只读 | 内核、模式、系统代理/TUN、流量与计数、自动回退状态 |
| `list_proxy_groups` | 只读 | 策略组、当前出口与成员（含最近延迟，0 为不可达） |
| `select_proxy_node` | 写入 | 切换手动策略组的成员节点 |
| `set_routing_mode` | 写入 | `rule` / `global` / `direct` |
| `test_node_delay` | 只读 | 按组或名单测速（使用设置中的测试地址/超时） |
| `set_system_proxy` | 写入 | 开/关系统代理（可能要求管理员授权） |
| `set_tun` | 写入 | 开/关 TUN（需已安装系统服务） |
| `list_connections` | 只读 | 活动连接（主机、进程、规则、链路、流量） |
| `close_connection` | 破坏性 | 按 id 断开一条连接 |
| `close_all_connections` | 破坏性 | 断开全部连接 |
| `get_logs` | 只读 | 最近内核日志（可按等级过滤；含主机名/进程路径，请谨慎外发） |
| `reload_kernel` | 写入 | 按当前配置重载内核 |
| `list_profiles` | 只读 | 订阅/本地配置列表与当前激活项（不返回订阅 URL 或本地路径） |
| `get_auto_fallback` | 只读 | 自动回退开关、间隔、上一个节点历史、失败计数与最近回退事件 |
| `set_auto_fallback` | 写入 | 开关自动回退，可选设置检测间隔（10–300 秒） |

### 安全说明

- 没有网络监听：stdio 由客户端进程拉起，桌面桥接只存在于 0700 数据目录内的 0600 Unix socket，并校验每次启动生成的随机令牌；与内核控制 socket 同级信任边界。
- 只有能读数据目录的同用户进程可以接入；请只在信任的 AI 客户端配置中添加 `--mcp`。
- `close_all_connections`、`set_tun`、`set_system_proxy` 会真实改变本机网络状态：TUN/系统代理可能弹出系统授权确认。`get_logs` 的内容可能包含访问过的域名与进程路径，不要将其转发到不可信服务。

## 节点自动回退

「设置 → 常规 → 连接行为」中的 **节点不可达时自动回退**（默认关闭）让手动策略组不再因单个死节点而断网：

- **何时检测**：切换节点后立即验证新节点（连续两次测速）；空闲时按所选间隔（15/30/60/120 秒，可通过 MCP 在 10–300 秒内任意设置）轮询当前手动节点的实际出口，连续两次不可达才判定故障。
- **回退到哪**：优先回到本会话中上一个节点（切换历史，最新优先），其次按策略组顺序尝试其他成员；每个候选节点先测速通过才切换，全部不可用时保持当前选择并冷却，避免在死节点间抖动。`DIRECT` 仅作为最后手段，`REJECT` 永不作为回退目标。
- **适用范围**：手动选择组（含全局模式下的 GLOBAL），嵌套组解析到最终叶节点；自动选择/故障转移/负载均衡组由内核自行调度，不受影响。直连模式不检测。
- **可见性**：回退会显示为成功提示并记入事件列表；设置页显示最近一次回退，远程 Web 状态与 MCP `get_auto_fallback` 可查询完整历史。切换节点时原有连接按「切换节点时断开原连接」偏好处理。

限制：回退历史只保存在本次运行内（重启后以当次切换建立新历史）；测速结论依赖设置中的测试地址，若该地址本身不可达而候选节点也无法通过测速，则不会误切换。
