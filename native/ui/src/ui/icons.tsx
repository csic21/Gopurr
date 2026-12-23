import type { ImageAsset } from "nsh";
import activity from "../../assets/icons/activity.svg";
import arrowDown from "../../assets/icons/arrow-down.svg";
import arrowDownLeft from "../../assets/icons/arrow-down-left.svg";
import arrowLeftRight from "../../assets/icons/arrow-left-right.svg";
import arrowUp from "../../assets/icons/arrow-up.svg";
import arrowUpRight from "../../assets/icons/arrow-up-right.svg";
import cable from "../../assets/icons/cable.svg";
import check from "../../assets/icons/check.svg";
import chevronDown from "../../assets/icons/chevron-down.svg";
import chevronRight from "../../assets/icons/chevron-right.svg";
import circle from "../../assets/icons/circle.svg";
import circleCheck from "../../assets/icons/circle-check.svg";
import copy from "../../assets/icons/copy.svg";
import download from "../../assets/icons/download.svg";
import ellipsisVertical from "../../assets/icons/ellipsis-vertical.svg";
import eye from "../../assets/icons/eye.svg";
import eyeOff from "../../assets/icons/eye-off.svg";
import fileText from "../../assets/icons/file-text.svg";
import globe from "../../assets/icons/globe.svg";
import layers2 from "../../assets/icons/layers-2.svg";
import layoutDashboard from "../../assets/icons/layout-dashboard.svg";
import listFilter from "../../assets/icons/list-filter.svg";
import network from "../../assets/icons/network.svg";
import panelLeft from "../../assets/icons/panel-left.svg";
import pencil from "../../assets/icons/pencil.svg";
import plus from "../../assets/icons/plus.svg";
import power from "../../assets/icons/power.svg";
import radar from "../../assets/icons/radar.svg";
import refreshCw from "../../assets/icons/refresh-cw.svg";
import rotateCcw from "../../assets/icons/rotate-ccw.svg";
import route from "../../assets/icons/route.svg";
import search from "../../assets/icons/search.svg";
import server from "../../assets/icons/server.svg";
import settings2 from "../../assets/icons/settings-2.svg";
import shieldCheck from "../../assets/icons/shield-check.svg";
import slidersHorizontal from "../../assets/icons/sliders-horizontal.svg";
import squareStop from "../../assets/icons/square-stop.svg";
import squareTerminal from "../../assets/icons/square-terminal.svg";
import trash2 from "../../assets/icons/trash-2.svg";
import x from "../../assets/icons/x.svg";

/**
 * Canonical Lucide SVG registry shared by both desktop and mobile UI layers.
 * Keys match the asset filenames under `assets/icons/` (camelCase) so shells
 * can map their own semantic names without duplicating static SVG imports.
 */
export const LUCIDE_ICONS = {
  activity,
  arrowDown,
  arrowDownLeft,
  arrowLeftRight,
  arrowUp,
  arrowUpRight,
  cable,
  check,
  chevronDown,
  chevronRight,
  circle,
  circleCheck,
  copy,
  download,
  ellipsisVertical,
  eye,
  eyeOff,
  fileText,
  globe,
  layers2,
  layoutDashboard,
  listFilter,
  network,
  panelLeft,
  pencil,
  plus,
  power,
  radar,
  refreshCw,
  rotateCcw,
  route,
  search,
  server,
  settings2,
  shieldCheck,
  slidersHorizontal,
  squareStop,
  squareTerminal,
  trash2,
  x,
} satisfies Record<string, ImageAsset>;

export type LucideIconName = keyof typeof LUCIDE_ICONS;

const ICON_ALIASES: Record<string, ImageAsset> = {
  activity,
  arrowDown: arrowDownLeft,
  arrowMoveDown: arrowDown,
  arrowMoveUp: arrowUp,
  arrowUp: arrowUpRight,
  cable,
  check,
  checkMark: check,
  chevronDown,
  chevronLeft: chevronRight,
  chevronRight,
  circle,
  circleCheck,
  conns: cable,
  copy,
  down: arrowDownLeft,
  download,
  ellipsis: ellipsisVertical,
  ellipsisVertical,
  eye,
  eyeOff,
  filter: listFilter,
  layers: layers2,
  logs: squareTerminal,
  mesh: network,
  network,
  overview: layoutDashboard,
  panel: panelLeft,
  pencil,
  plus,
  power,
  profiles: fileText,
  proxies: globe,
  radar,
  refresh: refreshCw,
  rotateCcw,
  route,
  rules: listFilter,
  search,
  server,
  settings: settings2,
  shield: shieldCheck,
  sliders: slidersHorizontal,
  stop: squareStop,
  subs: layers2,
  swap: arrowLeftRight,
  trash: trash2,
  up: arrowUpRight,
  x,
};

const DESKTOP_OVERRIDES: Record<string, ImageAsset> = {
  check: circleCheck,
  arrowDown,
  arrowUp,
};

/**
 * Resolves a semantic icon alias used by either desktop or mobile UI layers.
 * Desktop preserves historical overrides for `check`, `arrowDown` and `arrowUp`.
 */
export function resolveIcon(name?: string, family: "desktop" | "mobile" = "mobile"): ImageAsset {
  if (!name) return circle;
  if (family === "desktop" && name in DESKTOP_OVERRIDES) return DESKTOP_OVERRIDES[name];
  return ICON_ALIASES[name] ?? circle;
}
