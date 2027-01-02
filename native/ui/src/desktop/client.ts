import { host, platform, signal, setColorScheme, cleanup } from "nsh";
import { desktopUpdater } from "./nsh-update";
import { setAppLanguage, tr } from "../i18n";
import { mergeDesktopSnapshot } from "./snapshot";
import type { DesktopSnapshot, Page } from "./types";
export function mapHostPlatform(os: string): string {
  if (os === "macos") return "darwin";
  if (os === "windows") return "windows";
  if (os === "linux") return "linux";
  return "darwin";
}
export const desktopPlatform = signal(String(host.params.platform ?? mapHostPlatform(platform.os)));
export function isDesktopPage(value:unknown):value is Page {
  return typeof value==="string" && ["overview","subs","proxies","conns","mesh","rules","logs","settings"].includes(value);
}
export const page = signal<Page>(isDesktopPage(host.params.page) ? host.params.page : "overview");
export const state = signal<DesktopSnapshot>({apiVersion:2,status:{traffic:{}},prefs:{},network:{},features:{},profiles:[],groups:[],history:[],service:{},capabilities:{}});
export const snapshot = state;
let updater = host.params.nshUpdates === true
  ? desktopUpdater(update => state.set({...state(),update})) : undefined;
export const busy = signal("");
export const error = signal("");
export const transientError = signal("");
let transientFailure: string | null = null;
export const loaded = signal(false);
export const pendingImport = signal<{url:string;name?:string}|null>(null);
export const pendingProxiesFilter = signal<string|null>(null);
export const sidebarCollapsed = signal(false);
export const supportsDockVisibility = signal(false);
export const closeRequested = signal(false);
export const chromeInset = signal(Math.max(0,Number(host.params.nativeTitlebarInset??host.params.nativeTitlebar??host.params.desktopTitlebarInset??80)));
export const chromeHeight = signal(Math.max(38,Number(host.params.nativeTitlebarHeight??38)));
export let scopeId = "";
type Transport = (method:string,params:any)=>Promise<any>;
let desktopTransport:Transport|undefined;
let platformTransport:Transport|undefined;
let refreshing=false;
let refreshPending=false;
let activeRefresh:Promise<void>|undefined;
export function useDesktopTransport(business:Transport, platform:Transport, signedUpdates=false) {
  if (signedUpdates) {
    updater=desktopUpdater(update=>state.set({...state(),update}),true,
      ()=>platform("desktop.window.restart",{}));
  }
  desktopTransport=business;
  platformTransport=platform;
}
export function usePreviewTransport(transport:Transport) { useDesktopTransport(transport,transport); }
export async function nativeCall<T=any>(method:string,params:any={}):Promise<T> {
  if(platformTransport) return platformTransport(method,params);
  return await host.call(method,params,{timeout:0}) as T;
}
export async function call<T=any>(method:string,params:any={}):Promise<T> {
  if(updater && method.startsWith("desktop.update.")) return await updater.command(method) as T;
  if(desktopTransport) return desktopTransport(method,params);
  if(!host.available()) throw new Error("Launch Gopurr from its native desktop app.");
  const reply=await host.call("desktop.dispatch",{method,params},{timeout:0}) as {result?:T;error?:{message:string}|string};
  if(reply.error) throw new Error(typeof reply.error==="string"?reply.error:reply.error.message);
  if(!("result" in reply)) throw new Error("The desktop service returned an invalid reply.");
  return reply.result as T;
}

export function knownSnapshotRevisions(current: DesktopSnapshot | null | undefined, requestedPage: Page): Record<string, string> | undefined {
  const revisions = current?.revisions;
  if (!current || !revisions || typeof revisions !== "object") return undefined;
  let known: Record<string, string> | undefined;
  for (const [key, rev] of Object.entries(revisions)) {
    if (typeof rev !== "string" || !rev) continue;
    if (!Object.prototype.hasOwnProperty.call(current, key) || current[key] === undefined) continue;
    if (requestedPage === "proxies" && key === "groups" && rev.startsWith("slim:")) continue;
    if (!known) known = {};
    known[key] = rev;
  }
  return known;
}

export async function refresh():Promise<void> {
  if(refreshing && activeRefresh) {
    refreshPending=true;
    return activeRefresh;
  }
  refreshing=true;
  const task=(async()=>{
    try {
      while(true) {
        refreshPending=false;
        const requestedPage=page();
        const known=knownSnapshotRevisions(state(),requestedPage);
        const params=known?{page:requestedPage,scopeId,known}:{page:requestedPage,scopeId};
        const next=await call<DesktopSnapshot>("desktop.snapshot",params);
        if(next.apiVersion!==2) throw new Error("The desktop service and UI versions do not match.");
        // Object identities survive a JSON round trip only through this merge;
        // unchanged rows and controls then remain the same NSH nodes.
        if(updater) next.update=updater.snapshot(!!next.prefs?.checkAppUpdates);
        const merged=mergeDesktopSnapshot(state(),next,requestedPage);
        if(merged!==state())state.set(merged);
        loaded.set(true);
        if(transientFailure!==null){transientFailure=null;transientError.set("");}
        const appearance=next.prefs?.appearance;
        if(["system","light","dark"].includes(appearance)) setColorScheme(appearance);
        const lang=next.prefs?.language;
        if(["system","zh-Hans","en"].includes(lang)) setAppLanguage(lang);
        if(!refreshPending) return;
      }
    } finally {
      refreshing=false;
      activeRefresh=undefined;
      refreshPending=false;
    }
  })();
  activeRefresh=task;
  return task;
}
function isTransientFailure(message:string) {
  return message==="EOF" || message.startsWith("transport:") || message.includes("Desktop backend exited") || message.includes("desktop service exited again");
}
export function showDesktopFailure(message:string) {
  if(isTransientFailure(message)) {
    transientFailure=message;
    if(!transientError()) transientError.set(tr("桌面服务正在重新连接；这项操作没有生效，请稍后重试。","The desktop service is reconnecting; this request was not applied. Try again shortly."));
  } else {
    error.set(message);
  }
}
export async function run(key:string,fn:()=>Promise<any>):Promise<void> {
  if(busy()) return;
  busy.set(key); error.set("");
  try { await fn(); await refresh(); } catch(e) {showDesktopFailure(e instanceof Error?e.message:String(e));} finally {busy.set("");}
}
export function invoke(method:string,params:any={}) {return run(method,()=>call(method,params));}
export function navigate(value:Page) { page.set(value); void refresh().catch(e=>error.set(String(e))); }
export function clearTransientError() {
  transientFailure = null;
  transientError.set("");
}
let trayInvalidatedListener: (() => void) | undefined;
export function onTrayInvalidated(listener: (() => void) | undefined): () => void {
  trayInvalidatedListener = listener;
  return () => {
    if (trayInvalidatedListener === listener) trayInvalidatedListener = undefined;
  };
}
export function listenDesktopEvents() {
 if(!desktopTransport) cleanup(host.on("desktop.event",handleDesktopEvent));
}
export function handleDesktopEvent(payload:unknown) {
 const e=payload as {kind:string;value:any};
 if(e.kind==="show"&&e.value?.page)navigate(e.value.page);
 if(e.kind==="import"){pendingImport.set(e.value);navigate("subs");}
 if(e.kind==="closeRequested")closeRequested.set(true);
 if(e.kind==="tray")trayInvalidatedListener?.();
 if(e.kind==="chrome"){
   if(typeof e.value?.left==="number"&&Number.isFinite(e.value.left))chromeInset.set(Math.max(0,e.value.left));
   if(typeof e.value?.height==="number"&&Number.isFinite(e.value.height))chromeHeight.set(Math.max(38,e.value.height));
 }
 if(e.kind==="error")error.set(String(e.value));
 if(e.kind==="prefs")void refresh().catch(v=>error.set(String(v)));
}
