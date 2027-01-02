import { cleanup, effect, lifecycle, signal } from "nsh";
import { call } from "../../client";
import { tr } from "../../i18n";
import {
  defaultProbePort,
  deviceIP,
  filterMeshDevices,
  probeProtocol,
  serviceProtocol,
  type ClipboardPermissions,
  type ClipboardStatus,
  type MeshDevice,
  type MeshProbeResult,
  type MeshService,
  type MeshSnapshot,
  type PendingClipboardFile,
} from "../../shared/mesh";
import { androidCall, androidHost, copyText, haptic, openExternalUrl } from "../platform";
import {
  awaitingMeshPermission,
  connected,
  meshTunnel,
  message,
  refreshStatus,
  session,
  showToast,
} from "../store";
import type { Tone } from "../ui";

export type MeshTab = "devices" | "clipboard" | "sharing" | "settings";

export function formatServices(services?: MeshService[]): string {
  return serviceProtocol(services, ", ");
}

export function formatMeshTime(iso?: string): string {
  if (!iso) return "—";
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return iso;
  const d = new Date(ts);
  if (d.getUTCFullYear() <= 1970) return "—";
  const mm = String(d.getMonth() + 1).padStart(2, "0");
  const dd = String(d.getDate()).padStart(2, "0");
  const hh = String(d.getHours()).padStart(2, "0");
  const min = String(d.getMinutes()).padStart(2, "0");
  return `${mm}-${dd} ${hh}:${min}`;
}

export function createMeshController(onBack: () => void) {
  const snap = signal<MeshSnapshot | null>(null);
  const loaded = signal(false);
  const working = signal(false);
  const meshError = signal("");
  const tab = signal<MeshTab>("devices");
  const servicesDraft = signal("");
  const servicesDirty = signal(false);
  const search = signal("");
  const probePorts = signal<Record<string, string>>({});
  const probing = signal<Record<string, boolean>>({});
  const probeResults = signal<Record<string, MeshProbeResult>>({});
  const selectedDeviceId = signal("");
  const deviceSheetError = signal("");
  const portsSheetOpen = signal(false);
  const portsSheetError = signal("");
  const fallbackAuthNotice = signal("");
  const clipSnap = signal<ClipboardStatus | null>(null);
  const clipError = signal("");
  const clipPerms = signal<ClipboardPermissions | null>(null);

  let disposed = false;
  let requestSeq = 0;
  let userInitiatedConnect = false;
  let lastAutoOpenedAuthURL = "";

  cleanup(() => {
    disposed = true;
  });

  function applySnapshot(next: MeshSnapshot): boolean {
    snap.set(next);
    loaded.set(true);
    if (!servicesDirty()) servicesDraft.set(formatServices(next.status?.services));
    if (next.status?.running) {
      userInitiatedConnect = false;
      fallbackAuthNotice.set("");
    }
    const authURL = next.status?.authURL ?? "";
    if (
      androidHost() &&
      userInitiatedConnect &&
      !next.status?.running &&
      authURL &&
      authURL !== lastAutoOpenedAuthURL
    ) {
      lastAutoOpenedAuthURL = authURL;
      userInitiatedConnect = false;
      return true;
    }
    return false;
  }

  async function refreshClipboardPermissions() {
    if (!androidHost()) return;
    try {
      const perms = await androidCall<ClipboardPermissions>("android.clipboard.permissions");
      if (!disposed) clipPerms.set(perms);
    } catch {
      // Ignore when host does not expose Android clipboard permission helpers.
    }
  }

  async function loadStatus() {
    const seq = ++requestSeq;
    const [next, clip] = await Promise.all([
      call<MeshSnapshot>("mesh.status"),
      call<ClipboardStatus>("clipboard.status").catch(() => null),
    ]);
    if (disposed || seq !== requestSeq) return;
    if (clip) clipSnap.set(clip);
    void refreshClipboardPermissions();
    if (applySnapshot(next)) void openLogin();
  }

  effect(() => {
    if (lifecycle() !== "active") {
      if (!loaded() && !working()) void loadStatus().catch(() => {});
      return;
    }
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function poll() {
      try {
        if (!working()) await loadStatus();
      } catch (err) {
        if (!stopped && !disposed && !meshError()) meshError.set(message(err));
      } finally {
        if (!stopped && !disposed) {
          const st = snap()?.status;
          const fast = !!snap()?.busy || st?.state === "Starting" || st?.state === "NeedsLogin" || awaitingMeshPermission();
          timer = setTimeout(poll, fast ? 1500 : 4000);
        }
      }
    }
    void poll();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  });

  let lastTunnelKey = `${!!session()?.meshTunnel}|${!!session()?.connected}|${!!session()?.awaitingMeshPermission}`;
  effect(() => {
    const s = session();
    const key = `${!!s?.meshTunnel}|${!!s?.connected}|${!!s?.awaitingMeshPermission}`;
    if (key === lastTunnelKey) return;
    lastTunnelKey = key;
    if (loaded() && !working()) {
      void loadStatus().catch(() => {});
      void refreshStatus().catch(() => {});
    }
  });

  const status = () => snap()?.status;
  const busy = () => working() || !!snap()?.busy;
  const allowed = () => !!status()?.shieldsKnown && !status()?.shieldsUp;
  const blocked = () => status()?.blocked ?? [];
  const isBlocked = (id: string) => blocked().includes(id);
  const devices = () => {
    const s = status();
    return [...(s?.self?.id ? [s.self] : []), ...(s?.peers ?? [])];
  };
  const filtered = () => filterMeshDevices(devices(), search());
  const selectedDevice = () => {
    const id = selectedDeviceId();
    if (!id) return null;
    return devices().find((d) => d.id === id) ?? null;
  };
  const selIsSelf = () => !!selectedDevice() && selectedDevice()!.id === status()?.self?.id;
  const selIP = () => deviceIP(selectedDevice() ?? undefined);
  const selBlocked = () => !!selectedDevice() && isBlocked(selectedDevice()!.id);
  const selPort = () => {
    const dev = selectedDevice();
    if (!dev) return "22";
    return probePorts()[dev.id] ?? defaultProbePort(dev);
  };
  const selProbe = () => {
    const dev = selectedDevice();
    return dev ? probeResults()[dev.id] : undefined;
  };
  const selProbeTone = (): "success" | "danger" | "info" => {
    const st = selProbe()?.state;
    if (st === "connected" || st === "verified") return "success";
    if (st === "failed") return "danger";
    return "info";
  };

  async function mutate(fn: () => Promise<void>, syncOverview = false, errorTarget?: (msg: string) => void) {
    if (working()) return;
    working.set(true);
    if (errorTarget) errorTarget(""); else meshError.set("");
    requestSeq++;
    try {
      await fn();
      if (syncOverview) void refreshStatus().catch(() => {});
    } catch (err) {
      if (!disposed) {
        haptic("reject");
        const text = message(err);
        if (errorTarget) errorTarget(text); else meshError.set(text);
      }
    } finally {
      if (!disposed) working.set(false);
    }
  }

  function runAction(action: "connect" | "disconnect" | "refresh" | "allow" | "block" | "shieldsUp" | "shieldsDown" | "clearHistory") {
    if (action === "disconnect") {
      userInitiatedConnect = false;
      lastAutoOpenedAuthURL = "";
      fallbackAuthNotice.set("");
      meshError.set("");
      requestSeq++;
      void call<MeshSnapshot>("mesh.action", { action: "disconnect" })
        .then((next) => {
          if (!disposed) applySnapshot(next);
          void refreshStatus().catch(() => {});
        })
        .catch((err) => {
          if (!disposed) { haptic("reject"); meshError.set(message(err)); }
        });
      return Promise.resolve();
    }
    return mutate(async () => {
      const next = await call<MeshSnapshot>("mesh.action", { action });
      if (!disposed && applySnapshot(next)) {
        await performOpenLogin();
      }
    }, action !== "clearHistory");
  }

  function beginConnect() {
    haptic("impact");
    userInitiatedConnect = true;
    lastAutoOpenedAuthURL = "";
    fallbackAuthNotice.set("");
    return runAction("connect");
  }

  async function performOpenLogin() {
    const res = await call<{ url?: string }>("mesh.action", { action: "login" });
    const url = res?.url || status()?.authURL || "";
    if (!url) throw new Error(tr("暂无可用的登录链接，请稍后重试。", "No sign-in URL is available yet. Try again shortly."));
    if (!/^https?:\/\//i.test(url)) throw new Error(tr("登录链接格式无效。", "Invalid sign-in URL."));
    if (androidHost()) {
      try {
        if (!(await openExternalUrl(url))) throw new Error("URL could not be opened.");
        if (!disposed) {
          fallbackAuthNotice.set("");
          showToast(tr("已打开浏览器授权页，完成登录后自动更新。", "Opened browser for sign-in. Status refreshes automatically."), 4000);
        }
      } catch {
        if (!disposed) {
          const msg = tr(`无法打开浏览器，请手动访问：${url}`, `Could not open browser. Visit: ${url}`);
          fallbackAuthNotice.set(msg);
          showToast(msg, 4000);
        }
      }
    } else if (!disposed) {
      const msg = tr(`请在浏览器中打开登录链接：${url}`, `Open sign-in URL in browser: ${url}`);
      fallbackAuthNotice.set(msg);
      showToast(msg, 4000);
    }
    await loadStatus().catch(() => {});
  }

  function openLogin() {
    return mutate(performOpenLogin);
  }

  function openPortsSheet() {
    portsSheetError.set("");
    if (!servicesDirty()) servicesDraft.set(formatServices(status()?.services));
    portsSheetOpen.set(true);
  }

  function openServices() {
    const raw = servicesDraft().trim();
    if (!raw) return;
    return mutate(async () => {
      const next = await call<MeshSnapshot>("mesh.services", { services: raw, enabled: true });
      if (!disposed) {
        servicesDirty.set(false);
        portsSheetOpen.set(false);
        portsSheetError.set("");
        applySnapshot(next);
        haptic("confirm");
        showToast(tr("已开放并保存授权端口。", "Authorized ports saved and opened."));
      }
    }, true, (msg) => portsSheetError.set(msg));
  }

  function toggleAutoConnect() {
    const nextEnabled = !snap()?.autoConnect;
    return mutate(async () => {
      const next = await call<MeshSnapshot>("mesh.autoConnect", { enabled: nextEnabled });
      if (!disposed) {
        applySnapshot(next);
        showToast(nextEnabled ? tr("已开启启动时自动连接", "Auto-connect enabled") : tr("已关闭启动时自动连接", "Auto-connect disabled"));
      }
    });
  }

  function toggleClipboardEnabled(nextEnabled: boolean) {
    return mutate(async () => {
      const next = await call<ClipboardStatus>("clipboard.enable", { enabled: nextEnabled });
      if (!disposed) {
        clipSnap.set(next);
        haptic(nextEnabled ? "toggleOn" : "toggleOff");
        showToast(nextEnabled ? tr("已开启共享剪贴板", "Clipboard sharing enabled") : tr("已关闭共享剪贴板", "Clipboard sharing disabled"));
      }
      if (nextEnabled && androidHost() && !disposed) {
        try {
          let perms = await androidCall<ClipboardPermissions>("android.clipboard.permissions");
          if (!disposed) clipPerms.set(perms);
          if (!perms.batteryIgnored && !disposed) {
            perms = await androidCall<ClipboardPermissions>("android.clipboard.requestBackground");
            if (!disposed) clipPerms.set(perms);
          }
          if (!perms.notificationsGranted && perms.notificationsCanRequest && !disposed) {
            await androidCall("android.notifications.request").catch(() => null);
            await refreshClipboardPermissions();
          }
        } catch {
          // Host permission bridges are best-effort.
        }
      }
    }, false, (msg) => clipError.set(msg));
  }

  function toggleClipboardAutoSend(nextAutoSend: boolean) {
    return mutate(async () => {
      const next = await call<ClipboardStatus>("clipboard.enable", { enabled: clipSnap()?.enabled ?? true, autoSend: nextAutoSend });
      if (!disposed) {
        clipSnap.set(next);
        haptic(nextAutoSend ? "toggleOn" : "toggleOff");
        showToast(nextAutoSend ? tr("已开启自动发送", "Auto-send enabled") : tr("已关闭自动发送，可用磁贴/通知手动发送", "Auto-send off; use tile/notification to send manually"));
      }
    }, false, (msg) => clipError.set(msg));
  }

  async function requestClipboardBackgroundPermission() {
    if (!androidHost()) return;
    try {
      const perms = await androidCall<ClipboardPermissions>("android.clipboard.requestBackground");
      if (!disposed) {
        clipPerms.set(perms);
        haptic(perms.batteryIgnored ? "confirm" : "selection");
      }
    } catch (err) {
      if (!disposed) showToast(message(err), 3200);
    }
  }

  async function openClipboardAppPermissions() {
    if (!androidHost()) return;
    try {
      const perms = await androidCall<ClipboardPermissions>("android.clipboard.openPermissions");
      if (!disposed) clipPerms.set(perms);
    } catch (err) {
      if (!disposed) showToast(message(err), 3200);
    }
  }

  async function savePendingClipboardFile(pf: PendingClipboardFile) {
    if (!androidHost()) {
      showToast(tr("请在桌面端粘贴或保存文件", "Paste or save this file on desktop"), 3200);
      return;
    }
    try {
      await androidCall("android.clipboard.saveFile", {
        token: pf.token,
        fileName: pf.fileName || "file",
        mime: pf.mime || "application/octet-stream",
        size: pf.size,
      });
      if (!disposed) {
        haptic("impact");
        showToast(tr("正在接收并保存到 Download/Gopurr…", "Receiving to Download/Gopurr…"), 3200);
      }
    } catch (err) {
      if (!disposed) showToast(message(err), 3200);
    }
  }

  function dismissPendingClipboardFile(token: string) {
    return mutate(async () => {
      await call("clipboard.dismiss", { token });
      const next = await call<ClipboardStatus>("clipboard.status");
      if (!disposed) clipSnap.set(next);
    }, false, (msg) => clipError.set(msg));
  }

  function updateClipboardPeer(deviceId: string, patch: { allowSend?: boolean; allowReceive?: boolean; resetPin?: boolean }) {
    return mutate(async () => {
      const next = await call<ClipboardStatus>("clipboard.peer.update", { deviceId, ...patch });
      if (!disposed) {
        clipSnap.set(next);
        haptic("selection");
      }
    }, false, (msg) => clipError.set(msg));
  }

  function toggleBlock(id: string, nextBlocked: boolean, fromSheet = false) {
    return mutate(async () => {
      const next = await call<MeshSnapshot>("mesh.block", { id, blocked: nextBlocked });
      if (!disposed) {
        applySnapshot(next);
        haptic("confirm");
        showToast(nextBlocked ? tr("已在本机封禁该设备。", "Device blocked on this device.") : tr("已解除对该设备的封禁。", "Device unblocked."));
      }
    }, false, fromSheet ? (msg) => deviceSheetError.set(msg) : undefined);
  }

  async function probeDevice(device: MeshDevice) {
    const rawPort = (probePorts()[device.id] ?? defaultProbePort(device)).trim();
    const port = Number(rawPort);
    if (!Number.isInteger(port) || port < 1 || port > 65535) {
      haptic("reject");
      deviceSheetError.set(tr("检测端口须为 1–65535 的整数。", "Probe port must be an integer between 1 and 65535."));
      return;
    }
    haptic("impact");
    deviceSheetError.set("");
    probing.set({ ...probing(), [device.id]: true });
    try {
      const result = await call<MeshProbeResult>("mesh.probe", { id: device.id, protocol: probeProtocol(port), port });
      if (!disposed) {
        probeResults.set({ ...probeResults(), [device.id]: result });
        haptic(result.state === "connected" || result.state === "verified" ? "confirm" : "reject");
      }
    } catch (err) {
      if (!disposed) {
        haptic("reject");
        deviceSheetError.set(message(err));
      }
    } finally {
      if (!disposed) {
        const next = { ...probing() };
        delete next[device.id];
        probing.set(next);
      }
    }
  }

  async function copyMeshText(text: string, copiedMsg: string, fallbackMsg: string) {
    if (!text) return;
    if (androidHost()) {
      try {
        if (await copyText(text)) {
          if (!disposed) { haptic("confirm"); showToast(copiedMsg, 3200); }
          return;
        }
      } catch {
        // Fall through to showing text directly when clipboard bridge is unavailable.
      }
    }
    if (!disposed) showToast(fallbackMsg, 4000);
  }

  const copyIP = (ip: string) =>
    copyMeshText(ip, tr(`已复制组网 IP：${ip}`, `Copied mesh IP: ${ip}`), tr(`组网 IP：${ip}`, `Mesh IP: ${ip}`));
  const copyAddress = (ip: string, port: string) => {
    const addr = `${ip}:${port}`;
    return copyMeshText(addr, tr(`已复制地址：${addr}`, `Copied address: ${addr}`), tr(`连接地址：${addr}`, `Address: ${addr}`));
  };
  const copyAuthURL = () => {
    const url = status()?.authURL ?? "";
    return copyMeshText(url, tr("已复制登录链接", "Copied sign-in URL"), tr(`登录链接：${url}`, `Sign-in URL: ${url}`));
  };

  function openDeviceSheet(device: MeshDevice) {
    deviceSheetError.set("");
    selectedDeviceId.set(device.id);
  }

  function connectionStatusText(): string {
    const st = status();
    if (awaitingMeshPermission()) return tr("等待 VPN 权限", "Waiting for VPN permission");
    if (st?.running) return tr("已连接 Tailscale", "Connected to Tailscale");
    if (snap()?.busy || st?.state === "Starting") return tr("正在连接…", "Connecting…");
    if (st?.state === "NeedsLogin" || !!st?.authURL) return tr("等待浏览器授权登录", "Waiting for browser sign-in");
    if (st?.state === "NeedsMachineAuth") return tr("等待管理员审批", "Waiting for machine approval");
    return loaded() ? tr("尚未连接组网", "Mesh disconnected") : tr("正在读取状态…", "Loading status…");
  }

  function connectionStatusTone(): Tone {
    const st = status();
    if (awaitingMeshPermission()) return "warn";
    if (st?.running) return "success";
    if (snap()?.busy || st?.state === "Starting" || st?.state === "NeedsLogin" || !!st?.authURL) return "accent";
    if (st?.state === "NeedsMachineAuth") return "warn";
    return "muted";
  }

  function routeTag(): { label: string; tone: Tone } | null {
    if (!status()?.running) return null;
    if (awaitingMeshPermission()) return { label: tr("等待 VPN 权限", "VPN permission"), tone: "warn" };
    if (snap()?.accessReady) {
      if (connected()) return { label: tr("协同路由", "VPN + Mesh"), tone: "success" };
      if (meshTunnel()) return { label: tr("仅组网隧道", "Mesh tunnel"), tone: "success" };
      return { label: tr("路由就绪", "Route ready"), tone: "success" };
    }
    return { label: tr("路由未就绪", "Route pending"), tone: "warn" };
  }

  function routingSummary(): { text: string; badge: string; tone: Tone } {
    if (!status()?.running) {
      return {
        text: tr("连接组网后自动配置组网路由；切到直连或不开代理均不影响组网。", "Mesh routes activate once connected; works in Direct mode or without proxy."),
        badge: tr("未连接", "Off"),
        tone: "muted",
      };
    }
    if (awaitingMeshPermission()) {
      return {
        text: tr("系统正在请求 VPN 权限，用于仅转发组网设备虚拟 IP。", "Waiting for system VPN permission to route mesh virtual IPs only."),
        badge: tr("待授权", "Permission"),
        tone: "warn",
      };
    }
    if (snap()?.accessReady) {
      if (connected()) {
        return {
          text: tr("当前与代理 VPN 协同运行，组网设备优先走直连隧道。", "Running alongside proxy VPN; mesh devices route directly over tailnet."),
          badge: tr("协同路由", "VPN + Mesh"),
          tone: "success",
        };
      }
      if (meshTunnel()) {
        return {
          text: tr("独立组网隧道运行中，仅接管组网虚拟 IP，普通上网保持直连。", "Mesh-only tunnel active; only tailnet IPs are routed, regular traffic stays direct."),
          badge: tr("仅组网隧道", "Mesh tunnel"),
          tone: "success",
        };
      }
      return {
        text: tr("设备路由已就绪，可直接互通组网设备。", "Device routing is ready for mesh peers."),
        badge: tr("已就绪", "Ready"),
        tone: "success",
      };
    }
    return {
      text: androidHost()
        ? tr("组网已连但设备路由未就绪。可重新请求 VPN 权限，或检查应用范围设置。", "Mesh connected but routing is not ready. Retry VPN permission or check App scope.")
        : tr("组网已连；在连接页启动本地代理后可转发设备组网流量。", "Mesh connected. Start the local proxy from Connect to route mesh traffic."),
      badge: tr("未就绪", "Pending"),
      tone: "warn",
    };
  }

  function goBack() {
    void refreshStatus().catch(() => {});
    onBack();
  }

  const combinedError = () => meshError() || snap()?.error || snap()?.monitorError || "";
  const servicesText = () => formatServices(status()?.services);
  const selfIP = () => deviceIP(status()?.self);
  const selfIdentity = () => [selfIP(), status()?.tailnet].filter(Boolean).join(" · ");

  const tabItems = () => [
    {
      id: "devices",
      label: devices().length > 0 ? tr(`设备 (${devices().length})`, `Devices (${devices().length})`) : tr("设备", "Devices"),
      testID: "mesh-tab-devices",
    },
    {
      id: "clipboard",
      label: clipSnap()?.enabled ? tr("剪贴板 · 开", "Clip · On") : tr("剪贴板", "Clipboard"),
      testID: "mesh-tab-clipboard",
    },
    {
      id: "sharing",
      label: allowed()
        ? tr("本机共享 · 开", "Sharing · On")
        : !status()?.shieldsKnown && !!status()?.running
          ? tr("本机共享 · 待确认", "Sharing · ?")
          : tr("本机共享", "Sharing"),
      testID: "mesh-tab-sharing",
    },
    {
      id: "settings",
      label: tr("设置", "Settings"),
      testID: "mesh-tab-settings",
    },
  ];

  return {
    snap, loaded, working, meshError, tab, servicesDraft, servicesDirty,
    search, probePorts, probing, probeResults, selectedDeviceId, deviceSheetError,
    portsSheetOpen, portsSheetError, fallbackAuthNotice, clipSnap, clipError, clipPerms,
    status, busy, allowed, blocked, isBlocked, devices, filtered, selectedDevice,
    selIsSelf, selIP, selBlocked, selPort, selProbe, selProbeTone,
    isDisposed: () => disposed,
    runAction, beginConnect, openLogin, openPortsSheet, openServices,
    toggleAutoConnect, toggleClipboardEnabled, toggleClipboardAutoSend,
    requestClipboardBackgroundPermission, openClipboardAppPermissions,
    savePendingClipboardFile, dismissPendingClipboardFile, updateClipboardPeer,
    toggleBlock, probeDevice, copyIP, copyAddress, copyAuthURL, openDeviceSheet,
    connectionStatusText, connectionStatusTone, routeTag, routingSummary,
    goBack, combinedError, servicesText, selfIP, selfIdentity, tabItems,
  };
}

export type MeshController = ReturnType<typeof createMeshController>;
