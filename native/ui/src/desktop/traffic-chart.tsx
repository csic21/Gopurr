import { cleanup, createAnimatedValue, effect, lifecycle, reduceMotion, signal, Text, View } from 'nsh';
import { colors } from '../theme';
import { tr } from '../i18n';
import { elevation, fmtRate, material, TrafficPlot } from './ui';
import { TRAFFIC_WINDOW, trafficDomain, trafficScale, trafficSeries, trafficSmooth } from './traffic';
import type { TrafficRow, TrafficSample } from './traffic';

/**
 * The live traffic surface. Samples keep stable sequence numbers inside a
 * fixed 72-sample window ending at the newest sample, so the official Plot
 * update motion (400 ms, native animator) glides retained samples left and
 * brings the new one in from the right from the very first sample. Hovering
 * turns the axis row into an inspector without moving the layout; reduced
 * motion and reset histories snap.
 */
export function TrafficChart(p: { history: () => TrafficSample[]; compact?: boolean }) {
  let previous: TrafficRow[] = [], lastHistory: TrafficSample[] | null = null, lastLen = -1, lastUp = -1, lastDown = -1, firstUp = -1, firstDown = -1, scale = 1024;
  const rows = signal<TrafficRow[]>([]), smooth = signal<TrafficRow[]>([]), yMax = signal(scale), animate = signal(false), hover = signal<number | null>(null);
  effect(() => {
    const next = p.history();
    const len = next.length;
    const head = len > 0 ? next[0] : undefined;
    const tail = len > 0 ? next[len - 1] : undefined;
    if (
      next === lastHistory &&
      len === lastLen &&
      (tail?.up ?? -1) === lastUp &&
      (tail?.down ?? -1) === lastDown &&
      (head?.up ?? -1) === firstUp &&
      (head?.down ?? -1) === firstDown
    ) return;
    if (
      lastLen === len &&
      len > 0 &&
      (tail?.up ?? -1) === lastUp &&
      (tail?.down ?? -1) === lastDown &&
      (head?.up ?? -1) === firstUp &&
      (head?.down ?? -1) === firstDown &&
      next.every((s, i) => s === lastHistory?.[i] || (s.up === lastHistory?.[i]?.up && s.down === lastHistory?.[i]?.down))
    ) {
      lastHistory = next;
      return;
    }
    lastHistory = next;
    lastLen = len;
    lastUp = tail?.up ?? -1;
    lastDown = tail?.down ?? -1;
    firstUp = head?.up ?? -1;
    firstDown = head?.down ?? -1;
    const series = trafficSeries(previous, next);
    previous = series.rows;
    scale = trafficScale(series.rows, scale);
    const paused = reduceMotion() || lifecycle() !== 'active';
    animate.set(series.continuous && !paused);
    yMax.set(scale);
    rows.set(series.rows);
    smooth.set(trafficSmooth(series.rows));
  });
  const hoveredIndex = () => { const value = hover(); return value !== null && value >= 0 && value < rows().length ? value : -1; };
  const hovered = () => (hoveredIndex() >= 0 ? rows()[hoveredIndex()] : undefined);
  const secondsAgo = () => Math.max(0, rows().length - 1 - Math.max(0, hoveredIndex()));
  const accessibilityText = () => { const row = hovered(); return row ? tr(`${secondsAgo()} 秒前，下行 ${fmtRate(row.down)}，上行 ${fmtRate(row.up)}`, `${secondsAgo()} s ago, download ${fmtRate(row.down)}, upload ${fmtRate(row.up)}`) : null; };
  const history = () => p.history();
  const axisStart = () => history().length ? tr(`${TRAFFIC_WINDOW - 1} 秒前`, `${TRAFFIC_WINDOW - 1} s ago`) : "—";
  return <View style={{ flex: 1, minHeight: 0, gap: 5 }}>
    <View style={{ flex: 1, minHeight: 0 }}>
      <TrafficPlot
        testID="traffic-chart"
        data={rows()}
        smoothRows={smooth()}
        xDomain={trafficDomain(rows())}
        yMax={yMax()}
        animate={animate()}
        accessibilityText={accessibilityText()}
        onHoverChange={(index) => hover.set(index)}
        tooltip={<View style={{ flexDirection: "row", alignItems: "center", gap: 9, paddingHorizontal: 10, paddingVertical: 5, borderRadius: 8, borderWidth: 1, borderColor: colors().border, boxShadow: elevation("popover"), ...material("floating"), pointerEvents: "none" }}>
          <Text style={{ fontSize: 11, fontWeight: "500", color: colors().muted, fontVariant: "tabular-nums", numberOfLines: 1 }}>{tr(`${secondsAgo()} 秒前`, `${secondsAgo()} s ago`)}</Text>
          <Text style={{ fontSize: 11, fontWeight: "600", color: colors().down, fontVariant: "tabular-nums", numberOfLines: 1 }}>{`↓ ${fmtRate(hovered()?.down ?? 0)}`}</Text>
          <Text style={{ fontSize: 11, fontWeight: "600", color: colors().up, fontVariant: "tabular-nums", numberOfLines: 1 }}>{`↑ ${fmtRate(hovered()?.up ?? 0)}`}</Text>
        </View>}
      />
    </View>
    <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 10, height: 14 }}>
      <Text style={{ fontSize: 10.5, color: colors().faint, fontVariant: "tabular-nums", numberOfLines: 1 }}>{axisStart()}</Text>
      <Text style={{ fontSize: 10.5, color: colors().faint, numberOfLines: 1 }}>{tr("现在", "Now")}</Text>
    </View>
  </View>;
}

/**
 * A rate readout: the figure takes the channel color and the unit stays quiet,
 * so the eye reads magnitude before the label.
 */
export function TrafficRate(p: { value: string; color: string; size?: number }) {
  const opacity = createAnimatedValue(1); let previous = p.value;
  effect(() => { const value = p.value, paused = reduceMotion() || lifecycle() !== 'active'; if (paused) { previous = value; opacity.set(1); return; } if (value === previous) return; previous = value; opacity.set(.55); void opacity.timing(1, { duration: 180, easing: 'easeOut' }); });
  cleanup(() => { void opacity.stop(); });
  // NSH reacts inside JSX expressions: derive the figure and unit there so a
  // new sample updates both halves of the readout.
  return <View style={{ flexDirection: "row", alignItems: "baseline", gap: 4, opacity }}>
    <Text style={{ fontSize: p.size ?? 30, lineHeight: (p.size ?? 30) + 6, fontWeight: '600', letterSpacing: -0.9, color: p.color, fontVariant: 'tabular-nums' }}>{p.value.includes(' ') ? p.value.slice(0, p.value.lastIndexOf(' ')) : p.value}</Text>
    <If when={p.value.includes(' ')}><Text style={{ fontSize: (p.size ?? 30) * 0.44, fontWeight: '500', letterSpacing: -0.2, color: p.color, opacity: .72, fontVariant: 'tabular-nums' }}>{p.value.slice(p.value.lastIndexOf(' ') + 1)}</Text></If>
  </View>;
}
