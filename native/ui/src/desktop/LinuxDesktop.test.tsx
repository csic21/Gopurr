import { expect, open, test } from "nsh/test";
import { desktopFixtureTransport } from "./fixture";

for (const [width, height] of [[840,560],[1060,720]]) {
  test(`Linux native desktop renders shared pages at ${width}×${height}`, async () => {
    const dispatch = desktopFixtureTransport();
    const app = await open("../../Desktop.tsx", {
      width, height, platform:"linux", locale:"zh-CN",
      host:{
        params:{platform:"linux",nativeTitlebarInset:0,nshUpdates:true,signedUpdates:false},
        handlers:{
          "desktop.window.dirty":()=>{},
          "desktop.dispatch":async (input:unknown)=>{
            const {method,params}=input as {method:string;params:any};
            return {result:await dispatch(method,params)};
          }
        }
      }
    });
    const targets = {overview:"desktop-overview",subs:"desktop-profiles",proxies:"desktop-proxies",
      conns:"desktop-connections",mesh:"mesh-search",rules:"rules-search",logs:"desktop-logs",settings:"settings-scroll"};
    for (const [page,target] of Object.entries(targets)) {
      await app.host.send("desktop.event",{kind:"show",value:{page}});
      await app.waitFor("id:"+target);
    }
    expect(app.texts()).not.toContain("显示程序坞图标");
    expect(app.texts()).not.toContain("全局快捷键");
    await app.press("text:维护");
    await app.waitFor("text:在文件管理器中打开");
    expect(app.texts()).not.toContain("在访达中打开");
  });
}
