import { host } from "nsh";
import { checkForUpdate, downloadUpdate, installOnQuit } from "nsh/updater";
import { hasUnsavedDesktopDraft } from "./drafts";
import { tr } from "../i18n";

// Keep Gopurr's existing dialog. NSH owns the feed, trust, transfer and installation.
export function desktopUpdater(publish: (state: any) => void) {
  const enabled = host.params.signedUpdates === true;
  let status: any = {enabled, visible:false, phase:"idle"};
  let transfer: AbortController | undefined;
  let generation = 0;
  let started = false;
  function set(fields: any) {
    status = {...status,...fields};
    publish(status);
  }
  async function check(quiet: boolean) {
    const current = ++generation;
    set({phase:"checking", visible:!quiet, error:"", version:"", notes:""});
    try {
      const next = await checkForUpdate();
      if (current !== generation) return;
      if (next && !next.canInstall) throw new Error(tr("当前安装目录无法更新","This installation cannot be updated"));
      set({phase:next?"available":"current", visible:status.visible || (quiet && !!next),
           version:next?.version, notes:next?.notes});
    } catch (e) {
      if (current === generation) set({phase:"failed", error:String(e)});
    }
  }
  async function install() {
    const current = ++generation;
    transfer = new AbortController();
    let lastEmit = 0;
    let lastPct = -1;
    set({phase:"downloading", downloaded:0, total:0});
    try {
      await downloadUpdate(progress => {
        if (current !== generation) return;
        const total = progress.total ?? 0;
        const pct = total > 0 ? Math.floor((progress.received / total) * 100) : -1;
        const now = Date.now();
        const isTerminal = total > 0 && progress.received >= total;
        const shouldEmit = lastEmit === 0 || isTerminal || (now - lastEmit >= 100) || (pct >= 0 && pct - lastPct >= 1);
        if (shouldEmit) {
          lastEmit = now;
          lastPct = pct;
          set({downloaded:progress.received,total});
        } else {
          status = {...status, downloaded:progress.received, total};
        }
      }, {signal:transfer.signal});
      if (current !== generation) return;
      transfer = undefined;
      await installOnQuit();
      set({phase:"ready"});
    } catch (e) {
      if (current === generation) set({phase:"failed",error:String(e)});
    } finally {
      if (current === generation) transfer = undefined;
    }
  }
  return {
    snapshot(auto: boolean) {
      if (!started) {
        started = true;
        if (enabled && auto) void check(true);
      }
      return status;
    },
    async command(method: string) {
      if (!enabled) throw new Error("No signed NSH update feed in this build");
      switch (method) {
        case "desktop.update.check":
          if (["idle","failed","current"].includes(status.phase)) void check(false);
          else set({visible:true});
          break;
        case "desktop.update.install":
          if (status.phase === "available") void install();
          break;
        case "desktop.update.cancel":
          if (transfer || status.phase === "checking") {
            ++generation;
            transfer?.abort();
            transfer = undefined;
            set({phase:"idle",visible:false});
          }
          break;
        case "desktop.update.restart":
          if (status.phase !== "ready") return;
          if (hasUnsavedDesktopDraft()) throw new Error(tr("请先保存编辑内容","Save your changes first"));
          await host.call("desktop.window.restart",{});
          break;
        case "desktop.update.hide": set({visible:false}); break;
        case "desktop.update.show": set({visible:true}); break;
      }
    }
  };
}
