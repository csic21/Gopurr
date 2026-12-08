# Liquid Glass 跨平台策略

## 结论

Gopurr 应沿用 NSH 的「共享语义、平台原生材质」模型：页面结构、层级、间距和交互一致，材质由平台适配层决定。

这不是把 macOS 的玻璃外观复制到 Windows，也不是所有浮层都半透明。正确的分工是：

- macOS 26+：浮动表面使用系统 Liquid Glass；其后的内容可见，材料自带边缘和折射。
- macOS 14–25：使用 `backdropFilter` 的模糊作为回退，保持同样的透明度和层高。
- Windows：使用不透明或轻微半透明的实色表面，保留投影、边框和层高；不模糊窗口后备缓冲。
- Android / iOS：使用各自平台的 material、sheet 和 elevation，不伪造 Apple 玻璃。
- 远程 Web：可以用 CSS `backdrop-filter`，但它只属于 Web 控制台的视觉语言，不反过来定义原生端。

Telegram 在 macOS 和 Windows 上看起来不同，本质上也是这个模型：窗口 chrome、菜单和浮层跟随各自系统材质，内容层级和操作位置保持一致。不要追求像素级相同，要追求**同一产品语义在不同平台上的自然表达**。

## 当前 NSH 能力

本项目的 NSH 类型定义给出了两条独立通道：

1. **视图级玻璃**：`glassEffect` 只在 iOS 26 / macOS 26 及以后绘制 Apple Liquid Glass；其他平台继续绘制同一视图的 `backdropFilter`。因此玻璃视图必须保留有效的 `backdropFilter` 作为回退。
2. **窗口级材质**：`desktop.backdrop` 使用平台自己的**整窗**材质。源码已确认：macOS 把 `window / sidebar / popover / hud` 映射为 `NSVisualEffectMaterial`，Windows 11 22H2+ 把同一组角色映射为 Mica（2）、Mica Alt（4）与 Acrylic（3）。开启 backdrop 会让窗口本身变成可透视，不需要再单独设置 `transparent: true`。

`Backdrop::Sidebar` 是“整窗采用 sidebar 语义材质”，不是只给左栏铺材质。若只希望左栏有不同质感，应让左栏用半透明表面盖在整窗材质上，或继续用视图级材质；不要为了局部效果拆分窗口。

Windows 10 与 Windows 11 22H2 之前的系统不支持这些 system backdrop 类型。项目必须在该情况下回退到不透明窗口与实色表面，而不是把未支持的值当作已经生效。

此外：

- NSH 0.8.0 没有暴露「减少透明度」或「提高对比度」的运行时信号，不能假装已经支持这两项系统偏好。
- `reduceMotion()` 可用，必须继续用于关闭侧栏、弹窗和流量图的动画。
- Windows 的视图级 `backdropFilter` 会读取窗口后备缓冲；当前用实色表面规避硬边方块仍是合理的兼容策略。它是视图级模糊的问题，不等于窗口级 Mica/Acrylic 不可用。

## 平台矩阵

| 平台 | 窗口/侧栏 | 浮层、菜单、对话框 | 回退与约束 |
| --- | --- | --- | --- |
| macOS 26+ | 主窗口 `backdrop: "window"` 或整窗 `"sidebar"`；左栏用半透明表面叠加，内容卡片保持可读的实色底 | 共享 Modal/菜单用 `glassEffect: "regular"` + `backdropFilter`；独立弹层窗口才用 `backdrop: "popover"` | 窗口材质与视图玻璃是两条通道；整窗材质不能只作用于左栏；材料自带边缘时减少额外边框和阴影；在明暗、滚动内容上检查对比度 |
| macOS 14–25 | 侧栏使用实色或轻微半透明表面 | 半透明表面 + `backdropFilter` | 不能把 `glassEffect` 当作唯一填充，否则旧系统没有可见表面 |
| Windows 11 22H2+ | 主窗口 `backdrop: "window"`（Mica）或整窗 `"sidebar"`（Mica Alt）；左栏可用半透明表面，内容卡片保持实色 | 共享 Modal/菜单用半透明/实色表面与投影；独立弹层窗口才用 `backdrop: "popover"`（Acrylic） | 窗口材质是整窗属性；视图级 `backdropFilter` 仍会留下硬边方块；关闭弹窗后保留现有整窗重绘 |
| Windows 10 / 旧版 Windows 11 | 不透明主窗口 + 实色侧栏与内容区 | 实色表面 + 投影 | 系统 backdrop 不支持；不依赖 Mica / Acrylic |
| iOS 26+ | 导航与工具栏跟随系统；内容区使用语义表面 | 原生 `glassEffect` / 系统 sheet | 系统控件优先，不手绘玻璃按钮 |
| Android | 导航与表面使用 Material 语义；内容区保持对比度 | 原生 Sheet / Dialog / elevation | 不伪造 Liquid Glass；触控目标仍按 44/48 规则 |
| 远程 Web | 普通页面表面；侧栏可用轻微模糊但需有实色回退 | CSS `backdrop-filter` + 不透明边框/背景回退 | 只在支持 `backdrop-filter` 时启用；检查低端设备性能 |

## 语义 API 约定 | Semantic material API

页面不得直接判断 OS 来选材质。共享 UI 层应暴露按**用途**命名的材质角色：

```ts
type MaterialRole =
  | "canvas"      // 页面底色
  | "surface"     // 卡片、分组、内容表面
  | "sidebar"     // 侧栏和导航外壳
  | "floating"    // 菜单、选择器、浮动保存条
  | "dialog"      // 对话框面板
  | "scrim"       // 对话框背后的遮罩
  | "status";     // 标题栏的持续状态胶囊

type MaterialSpec = {
  backgroundColor: string;
  glassEffect?: "regular" | "clear";
  backdropFilter?: string;
  borderColor?: string;
  boxShadow?: unknown[];
};

function material(role: MaterialRole): MaterialSpec;
```

落地形式不必一次引入新的抽象仓库：先把现有 `native/ui/src/desktop/ui.tsx` 的 `glassFill()` 改名为按角色的 `material(role)`（或在其旁增加薄封装），并保留 `tint()` 与 `elevation()`。页面只请求 `floating` / `dialog` / `sidebar` 等角色，不直接写 `platform.os === "windows"`，也不在页面里拼 `glassEffect` 与 `backdropFilter`。

颜色仍来自 `internal/app/theme.go` → `native/ui/src/theme.ts` 的语义 palette；`material()` 只负责把 palette 颜色、透明度、玻璃/模糊/实色回退、边框和投影组合成一个表面。不要把 `glassEffect`、`backdropFilter` 这类平台能力塞进颜色 token，也不要在页面里直接读 palette 后自行拼一个材质。颜色 token 回答“是什么颜色”，material 回答“这个表面如何建立在背景上”。

适配规则：

- `surface`、`canvas`：永远返回可读的实色或近乎实色的表面；玻璃不是默认值。
- `sidebar`：macOS 26+ 可用玻璃；Windows 和旧 macOS 使用实色/轻透明表面。若使用整窗 `Backdrop::Sidebar`，这里的表面必须半透明，才能露出整窗材质。当前主窗口没有开启整窗 backdrop，侧栏后面是同色的窗口画布，因此继续使用 `c8` 的高不透明度前景层；把它调成更透明的“肉眼可见玻璃”只会得到灰雾，且会降低导航文字的长期可读性。
- `floating`、`dialog`：macOS 26+ 使用 `glassEffect` + `backdropFilter`；旧 macOS 只使用 `backdropFilter`；Windows 只使用实色表面和投影。对话框使用 `c8`，菜单、选择器和浮动保存条使用略实的 `cc`，既保留磨砂层次，也保护密集文字与底部操作。
- `scrim`：所有平台都保留遮罩色；只有 macOS 26+ 叠加玻璃，Windows 不加模糊。
- `status`：只用于标题栏右上角的固定状态胶囊。macOS 26+ 使用 `regular` 玻璃和 16 像素回退模糊，亮色 `b8`、深色 `12` 的填充保证 11.5 号文字与 6 像素状态点可读；Windows 保留亮色 `cc`、深色 `09` 的实色微透底，不复制系统玻璃。

当前 `native/ui/src/desktop/ui.tsx` 已把侧栏、状态胶囊、菜单/选择器、浮动保存条、对话框和遮罩收进 `material(role)`；`app.tsx` 与 `nav-flight.tsx` 不再自己判断平台材质。后续新增表面应先补角色和平台回退，再由页面按用途取材质。

主窗口的系统材质不是一个单独的视图组件：在独立桌面应用里，它来自 `nsh.json` 的 `window.backdrop`，也可以在 `<Window backdrop="...">` 上设置。`MainWindowOptions` 会读取 `window` 下的 `backdrop`，并在首帧把窗口属性下发给已经创建的主窗口；因此两种入口最终走同一个 `WindowAttributes.backdrop`。

`backdrop` 只属于窗口，不属于 View。`WindowKind::Popup` 或 `WindowKind::Overlay` 只决定窗口行为，不会自动带上对应的材质；如果确实要做一个独立的 popover 窗口，需要同时设置 `kind`、`backdrop` 和透明/无框等属性，并单独验证关闭、焦点和减少动态效果。Gopurr 现有的共享 Modal 与菜单都是同一主窗口内的 NSH `Dialog` / `Menu`，不属于这条路径。

## 落地顺序

1. **统一语义层**：已完成。`glassFill` / `dialogBackdrop` 的平台判断已收敛到 `material(role)`，Windows 保持实色行为。
2. **浮动表面**：已完成共享 Modal、菜单/选择器、浮动保存条和标题栏状态胶囊。不要给所有卡片加玻璃。
3. **侧栏**：已按真实 AppKit 合成图评估。当前侧栏使用 `c8` 填充加玻璃，但在同色窗口画布上没有可透出的内容层次；继续降低不透明度不会产生有意义的折射，只会让导航变灰。保持现状，等窗口级材质可用后再重新评估。
4. **窗口级材质单独立项**：先做一个可回退的主窗口 `backdrop` 试验，macOS 用 `window`，Windows 11 用 `window`；侧栏再评估整窗 `sidebar`（Windows 为 Mica Alt）。这项试验只改窗口属性，不与视图级 `glassEffect` 混在同一个开关里。
   试验时必须临时让根背景和左栏背景透出整窗材质，并验证所有页面卡片仍然不透明可读；否则新增的 `backdrop` 只会被现有不透明根背景完全盖住，看起来像没有生效。
   两种等价入口：在 `native/ui/nsh.json` 增加 `"window": { "backdrop": "window" }`，或在 `native/ui/Windows.tsx` 的主 `<Window>` 传 `backdrop="window"`。两者都走 `WindowAttributes.backdrop`，优先选一个作为单一事实来源，不要同时维护两份不同的值。
   还要验证 NSH 的页面/对话框默认背景：macOS 与 Windows 的导航层都会为每个页面铺不透明的 `window_color`；若主窗口 backdrop 开启而页面仍画这层，系统材质会被完全遮住。当前 `ScreenConfig` 只暴露 header 的 `background_color`，没有页面底透明的公开开关，所以本项在验证通过前只能标为“探测项 / 需上游支持”，不能宣称已经可用。
5. **最后做平台细节**：Windows 的 Mica 只用于窗口背景，不用于对话框内部；Android/iOS 使用各自系统控件和 sheet。

平台分支集中在 `ui.tsx`；`app.tsx` 与 `nav-flight.tsx` 只请求角色。新增或调整材质时运行全部 `native/ui` 测试，并比对 1060×720 与 840×560 的明暗截图。调整一个角色就能统一所有同类表面，不需要八页各改一遍。

## 无障碍与回退

- 文字在实际玻璃背景上仍需达到 4.5:1；不能只测纯色表面。
- 玻璃表面必须有实色回退，不能在旧系统上变成“只有内容、没有底”。
- 减少动态效果时直接显示最终材质和位置，不做玻璃扩散或缩放动画。
- 当前 NSH 没有减少透明度/高对比度信号；若后续版本提供，应在 material 层统一降级为不透明表面，而不是每个页面自己判断。
- 状态不能只靠玻璃颜色或边缘表达；保留文字、图标、勾选或边框。
- 键盘焦点环必须画在玻璃之上，不能因为材料层或遮罩被覆盖。

## 按压抬升与折射：参考 Telegram 的边界

Telegram macOS 的 `GlassSegmentView` 是目前最接近目标的开源参考（`TelegramMessenger/telegram-macos`，GPL）。它把交互和材质分成两层：

- **交互层（可移植）**：`mouseDown` 立即让选中透镜进入 lifted 状态，`mouseUp` 后至少保持 350ms；移动时连续更新位置，松手才提交选择。抬升并非一次简单的 scale：`GlassTouchEffect` 以速度方向做轻微非等比拉伸和 4pt 外扩，抬起弹簧 `mass 1.36 / stiffness 568 / damping 39.7`，回落弹簧 `mass 2.0 / stiffness 460 / damping 21.8`。
- **折射层（不可直接移植）**：真正的弯折来自 macOS 26 的 `CASDFGlassDisplacementEffect`、`CASDFKeyFillHighlightEffect`、`CABackdropLayer` 等未公开 AppKit/Core Animation 类型，再叠加 `glassBackground` / `glassForeground` 私有滤镜。Telegram 对这些类做运行时探测，缺失时回退为普通玻璃或纯色。

因此本项目不复制私有透镜实现，也不把“半透明白片 + 阴影”称为液态折射。可复刻的是**时序、尺度、边缘高光和可访问的按压反馈**；真正的透镜弯折需要 NSH 先暴露公开的位移/折射 API，或另做一层经过审核的原生宿主能力。

尝试过的 `Button role="tab"` 组合控件因 `onPressDown`/`onPressUp` 可用、但没有原生 `Tabs` 的方向键焦点语义，键盘回归测试失败，已撤回；不应为了按压动画牺牲 `tablist` 的键盘行为。

## 验收

- 1060×720 与 840×560，浅色与深色，检查概览、代理、订阅、设置、共享 Modal、菜单、浮动保存条。
- 在 macOS 26+ 检查真实 Liquid Glass；在旧 macOS 检查仅有 `backdropFilter` 的回退。
- Windows 检查对话框周围没有硬边透明方块；关闭弹窗后整窗仍能重绘。
- 检查滚动内容经过玻璃时的文字对比度、焦点环、禁用态和长文本换行。
- 开启减少动态效果，确认侧栏、弹窗和流量图直接到最终状态。
- 不做“截图非空”验收；必须实际查看渲染图。
