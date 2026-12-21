import { Image, mount, Text, View, windowSize } from "nsh";
import iconMaster from "../assets/icon-master.png";
import tray from "../assets/tray.png";
import trayWindowsDark from "../assets/tray-windows-dark.png";
import trayWindowsLight from "../assets/tray-windows-light.png";

const appSizes = [64, 32, 24, 16];
const traySizes = [16, 18, 24, 32];
const taskbarSizes = [16, 20, 24, 32];

function ScaleColumn(p: { source: any; size: number; height: number; gap: number; label: string; color: string; tint?: string }) {
  return (
    <View style={{ width: 136, alignItems: "center", gap: p.gap }}>
      <View style={{ height: p.height, alignItems: "center", justifyContent: "flex-end" }}>
        <Image
          src={p.source}
          style={{ width: p.size, height: p.size, objectFit: "contain", ...(p.tint ? { tintColor: p.tint } : {}) }}
        />
      </View>
      <Text style={{ fontSize: 22, color: p.color }}>{p.label}</Text>
    </View>
  );
}

function BrandCard(p: { dark: boolean }) {
  const bg = p.dark ? "#17181e" : "#fafbfe";
  const fg = p.dark ? "#f0f1f5" : "#18243e";
  const muted = p.dark ? "#b0b4c1" : "#626a7c";
  const line = p.dark ? "#30333e" : "#dce0ea";
  const ink = p.dark ? "#ffffff" : "#000000";
  return (
    <View style={{ flex: 1, minWidth: 0, borderRadius: 32, backgroundColor: bg, padding: 40, gap: 24 }}>
      <View style={{ flexDirection: "row", alignItems: "center", gap: 32 }}>
        <Image src={iconMaster} style={{ width: 224, height: 224, objectFit: "contain" }} />
        <View style={{ gap: 12 }}>
          <Text style={{ fontSize: 48, fontWeight: "600", color: fg }}>Gopurr</Text>
          <Text style={{ fontSize: 24, color: muted }}>自然蜷睡 · 纯黑与纯白</Text>
        </View>
      </View>
      <View style={{ height: 2, backgroundColor: line }} />
      <Text style={{ fontSize: 24, color: muted }}>应用图标 / 侧栏</Text>
      <View style={{ flexDirection: "row", alignItems: "flex-end", gap: 32 }}>
        <Each of={appSizes}>
          {(size) => (
            <ScaleColumn source={iconMaster} size={size() * 2} height={128} gap={16} label={`${size()} px`} color={muted} />
          )}
        </Each>
      </View>
      <View style={{ height: 2, backgroundColor: line }} />
      <Text style={{ fontSize: 24, color: muted }}>菜单栏 · 单色轮廓</Text>
      <View style={{ flexDirection: "row", alignItems: "flex-end", gap: 32 }}>
        <Each of={traySizes}>
          {(size) => (
            <ScaleColumn source={tray} size={size() * 2} height={64} gap={20} label={`${size()} px`} color={muted} tint={ink} />
          )}
        </Each>
      </View>
    </View>
  );
}

function BrandSheet() {
  return (
    <View style={{ flex: 1, height: "100%", backgroundColor: "#e5e7ed", padding: 40, flexDirection: "row", gap: 32 }}>
      <BrandCard dark />
      <BrandCard dark={false} />
    </View>
  );
}

function TrayPanel(p: { dark: boolean; height: number }) {
  const bg = p.dark ? "#202020" : "#f3f3f3";
  const fg = p.dark ? "#ffffff" : "#000000";
  const muted = p.dark ? "#bfbfbf" : "#555555";
  const source = p.dark ? trayWindowsDark : trayWindowsLight;
  const compact = p.height < 640;
  const big = compact ? 96 : 128;
  return (
    <View style={{ flex: 1, minWidth: 0, borderRadius: 12, backgroundColor: bg, padding: 20, gap: compact ? 12 : 18 }}>
      <Text style={{ fontSize: 14, fontWeight: "600", color: fg }}>{p.dark ? "深色任务栏" : "浅色任务栏"}</Text>
      <View style={{ flex: 1, minHeight: 0, alignItems: "center", justifyContent: "center" }}>
        <Image src={source} style={{ width: big, height: big, objectFit: "contain", imageRendering: "pixelated" }} />
      </View>
      <Text style={{ fontSize: 12, color: muted }}>实际尺寸 / px</Text>
      <View style={{ flexDirection: "row", justifyContent: "space-between", alignItems: "flex-end" }}>
        <Each of={taskbarSizes}>
          {(size) => (
            <View style={{ alignItems: "center", gap: 10 }}>
              <Image src={source} style={{ width: size(), height: size(), objectFit: "contain" }} />
              <Text style={{ fontSize: 11, color: muted }}>{String(size())}</Text>
            </View>
          )}
        </Each>
      </View>
      <View style={{ flexDirection: "row", alignItems: "center", gap: 16 }}>
        <Image src={source} style={{ width: 64, height: 64, objectFit: "contain", imageRendering: "pixelated" }} />
        <Text style={{ fontSize: 11, color: muted }}>16 px · 4 倍像素放大</Text>
      </View>
    </View>
  );
}

function TraySheet() {
  const size = windowSize();
  return (
    <View style={{ flex: 1, height: "100%", backgroundColor: "#ffffff", padding: 24, gap: size.height < 640 ? 12 : 16 }}>
      <View style={{ gap: 4 }}>
        <Text style={{ fontSize: 22, fontWeight: "600", color: "#000000" }}>Gopurr · Windows 托盘 · C</Text>
        <Text style={{ fontSize: 12, color: "#555555" }}>圆底与双耳剪影 · 实际运行 PNG · 随任务栏明暗切换</Text>
      </View>
      <View style={{ flex: 1, minHeight: 0, flexDirection: "row", gap: 20 }}>
        <TrayPanel dark={false} height={size.height} />
        <TrayPanel dark height={size.height} />
      </View>
      <Text style={{ fontSize: 11, color: "#555555" }}>资源渲染预览；Windows 通知区域的实际显示仍需实机验收。</Text>
    </View>
  );
}

function IconPreview() {
  return (
    <View style={{ flex: 1, height: "100%" }}>
      <If when={windowSize().height >= 900}>
        <BrandSheet />
      </If>
      <If when={windowSize().height < 900}>
        <TraySheet />
      </If>
    </View>
  );
}

mount(IconPreview);
