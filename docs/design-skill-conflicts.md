# 设计 Skill 冲突矩阵

## 安装状态

以下 skill 已安装到用户级目录，并由 Codex 识别：

| Skill | 路径 | 用途 |
| --- | --- | --- |
| `nsh` | `/Users/karl/.agents/skills/nsh` | NSH API、组件语义、测试与构建 |
| `nsh-design-guides` | `/Users/karl/.agents/skills/nsh-design-guides` | NSH 规范性设计规则 |
| `impeccable` | `/Users/karl/.agents/skills/impeccable` | 层级、排版、布局、无障碍与最终评审 |
| `emil-design-eng` | `/Users/karl/.agents/skills/emil-design-eng` | 按压、悬停、弹层原点、动效与交互手感 |
| `refactoring-ui`（可选） | `/Users/karl/.agents/skills/refactoring-ui` | 灰度层级、间距、视觉权重审查 |

`impeccable` 的安全审计有 CRITICAL 级提示。核实后的实际风险是：默认会持久化评审结果、可能安装 hooks，并且截图模块可加载远程资源。项目内使用它时只读取 `reference/` 规范，不执行 `scripts/impeccable`、不开启 hooks、不登录、不写远程报告。

## 规范优先级

1. `AGENTS.md` 与 `DESIGN.md` 决定产品的视觉意图、平台范围和验收标准。
2. `nsh-design-guides` 决定 NSH 的机制正确性：语义组件、键盘、焦点、动效工具、平台适配。
3. `nsh` 决定 API、测试和构建方式；不得发明不存在的属性。
4. `impeccable`、`emil-design-eng`、`refactoring-ui` 是审查透镜，不是视觉指令；与项目已确定的「现代仪器台」方向冲突时，以项目为准。
5. 平台专属建议只在该平台生效，不能跨平台套用。

## 冲突矩阵

| 来源 | 项目规则 | Skill 规则 | 分类 | 决策与动作 |
| --- | --- | --- | --- | --- |
| NSH 设计指南 | 桌面控件 30 高；移动端触控目标按 Android 48dp | NSH 明确区分桌面 24–32pt 控件和移动触控目标，Android 为 48dp | `platform-specific` | 桌面保持 30 高控件；移动图标按钮、主要操作、输入框与分段标签达到 48dp，行高 ≥54。已按 48dp 落地（原 44pt 为 iOS 线，Android 侧偏小）。 |
| NSH 设计指南 | 桌面正文 12–13，移动正文可更小 | NSH 移动正文建议至少 16pt | `platform-specific` | 只在移动端评估 16pt 正文；桌面 12–13 是既定密度，不套用移动字号。 |
| Impeccable | 侧栏选中项是 8 圆角胶囊，并明确“不在圆角上绘制左缘竖线” | Craft floor 拒绝圆角盒单边竖条装饰 | `non-conflict`（与后文一致） | 统一以 `DESIGN.md` 后文和实现为准；修正前文残留的“左缘 2.5 像素竖线”。 |
| Impeccable | 订阅当前项使用 3.5px 强调色状态条 | Craft floor 拒绝单边竖条；建议用完整边框、底色或前置图标 | `project-overrides-skill` | 这是当前项的持续状态标记，不是通用卡片装饰；保留项目视觉。若后续改版，可统一为完整强调边框 + 状态文字。 |
| Impeccable | 概览与组网卡片只在已连接时使用极淡的顶部氛围光 | 同上，但顶部柔光不是单边竖条 | `non-conflict` | 实现已移除生硬左缘竖条；继续要求同时有状态文字/圆点，不能只靠颜色。 |
| NSH 设计指南 | macOS 26+ 使用玻璃，Windows 使用实色遮罩且不模糊 | NSH 要求 Liquid Glass 必须有非 Apple 回退 | `platform-specific` | 采用 `docs/liquid-glass-platform-strategy.md` 的语义 material 层；macOS 26+ 玻璃，旧 macOS 模糊，Windows 实色。 |
| Impeccable / Emil | 弹窗进入 280ms、退出 160ms | Emil 建议 UI 动效通常 150–250ms，弹窗可更长 | `non-conflict` | 保留 280/160；弹窗属于允许的例外，且关闭比进入快。 |
| Emil | 侧栏切换 280ms、按压反馈 100–160ms | Emil 建议避免对高频键盘操作做动画 | `non-conflict` | 键盘切换侧栏已有减少动态效果路径；继续验证连续点击和中途反向。 |
| NSH 设计指南 | 共享 Modal 在 macOS 使用玻璃，Windows 使用实色 | NSH 的弹层应使用原生 Dialog/overlay，不能手绘 | `non-conflict` | 现有实现已使用 NSH `Dialog`；材质分支保留在样式层。 |
| Impeccable | 项目已有 `DESIGN.md` 和固定 palette | Impeccable 可能要求 `PRODUCT.md`、浏览器截图、detector、持久化报告 | `project-overrides-skill` | 只使用其 native/reference 评审方法；不生成 `PRODUCT.md`，不运行 detector 或持久化。 |
| Emil | 项目使用 NSH 原生控件和 `createAnimatedValue` | Emil 示例多为 CSS/Motion/React | `project-overrides-skill` | 只取交互原则（按压、悬停、原点、时长），实现必须使用 NSH 动画 API。 |
| Refactoring UI | 项目已有语义 token 和受约束间距 | Refactoring UI 建议灰度优先、约束尺度 | `non-conflict` | 作为层级审查清单；不引入 Tailwind、不替换现有 token。 |
| NSH 设计指南 | 组件来自共享 `native/ui/src/desktop/ui.tsx` 等 | NSH 要求一层 app-owned `ui`，特性页面不直接 import `nsh/base`、不重设控件 | `skill-overrides-project`（已落地第一步） | 原实现是桌面/移动两套 ui 层同名复制。2026-12 已收敛：共享原语与全部 chrome 颜色进 `native/ui/src/ui/foundation.ts`，两层 ui 改为委托并保留各自密度；feature 页面改用 `PressableRow`/`Meter`/`TextInput`/`CheckboxControl` 包装。`scripts/check-ui-foundations.py`（`make native-check`）禁止 hex 散落与 feature 直连 `nsh/base`。页面壳、路由与 store 仍按平台分开（官方的 Desktop/Mobile family 划分）。 |
| NSH 设计指南 | 配色是 Go palette 生成的 `theme.ts` 常量，切换靠重挂页面栈 | token 定义在 `nsh.json` 的 theme，`token()`/类随外观原生更新 | `non-conflict`（已落地） | `sync-assets.py` 同时生成 `native/ui/theme.json`（cssVars token），`colors()` 改为经 `token()` 读取；明暗双分支的页面栈重挂保留：实测 NSH 原生按钮内容不随配色重绘，待 NSH 版本行为变化后评估去掉。 |
| NSH 设计指南 | 桌面选择器/溢出菜单曾用 `Popover` 组合手写，移动导航是信号 page/subpage | `Select` 应包原生 `Select`、`Menu` 应包 `Menu`+`Submenu`、手机导航用 `NavStack` | `skill-follows-project`（已落地 Select/Menu） | 2026-12 已迁移：桌面 Select 使用 NSH `Select`（`presentation="popover"`，概览策略菜单向上展开避免最小窗口裁切），溢出菜单改用 `Menu`/`MenuItem`/`MenuSeparator`；YAML 编辑器改为 NSH `Editor`，更新说明改用 `TextView`，移动端 Toast 改用 `ToastManager`/`ToastStack`，触觉反馈改用 `nsh/mobile` 的 `Haptics`。NavStack 尚未迁移：子页含编辑器草稿与返回确认，迁移需同时改 store/BackHandler 并做 Android 预测返回真机验收，列为后续项，不在本轮冒险替换。 |
| NSH 设计指南 | 桌面控件设置 `cursor: pointer` | 控件不设 cursor（默认箭头），仅链接用手型 | `skill-follows-project`（已改项目） | 已去掉桌面控件的 `cursor: pointer`；流量图保留 `crosshair`（实际操作光标）。 |
| NSH 设计指南 | 动效分散在 `internal/app/motion.go` 与 NSH 页面 | NSH 要求每个页面有 motion inventory | `skill-overrides-project`（仅流程补充） | 不重写动效代码；后续 UI 改动在 `DESIGN.md` 或页面说明中记录 motion inventory，并实际验证。 |

## 使用流程

1. 先读 `DESIGN.md` 和 `AGENTS.md`，确定视觉与平台范围。
2. NSH 页面改动前读 `nsh-design-guides` 的相关章节；涉及 API 时读 `nsh` 的 mode 页面和本地 `.nsh/types`。
3. 用 `impeccable` 的 `critique-rubric.md`、`operate.md`、`craft-floor.md` 做评审；只读，不执行 scripts。
4. 用 `emil-design-eng` 检查按压、悬停、焦点、弹层原点、过渡与减少动态效果。
5. 用 `refactoring-ui` 检查灰度层级、间距 rhythm 和信息权重，不引入它的 Web 样式栈。
6. 最后运行项目验收：`nsh check native/ui`、`nsh test native/ui`、相关 Go 测试，并在 1060×720 / 840×560 的明暗截图中实际查看。

当两个 skill 给出相反建议时，按上面的优先级裁决，并在 PR 或设计说明中写一句“为什么选择项目规则”，不要静默忽略。
