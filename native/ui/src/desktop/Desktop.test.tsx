import { test, open, expect } from "nsh/test";
import { desktopFixtureTransport } from "./fixture";
import { mergeDiff } from "./proxies";
import { buildNodeValue, extractNodeForm } from "./proxy-helpers";
import { navigationLayout } from "./navigation";
import { brandInterpolation, brandLayout, navFlightGeometry } from "./nav-flight";
import { switchThumbTransform } from "./ui";
function host(reject=false) { const dispatch=desktopFixtureTransport();return {handlers:{"desktop.window.dirty":()=>{},"desktop.file.open":()=>({path:null}),"desktop.file.save":()=>({path:"/tmp/exported.yaml"}),"desktop.clipboard.write":()=>({written:true}),"desktop.dispatch":async(value:unknown)=>{const v=value as {method:string;params:any};if(reject&&v.method==="desktop.profiles.import")return {error:{message:"Download failed; draft retained."}};return {result:await dispatch(v.method,v.params)};}}}; }
test("desktop proxy latency testing never switches selection",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-proxies");await app.waitFor("id:proxy-香港 01");await app.press("id:test-proxy-香港 01");expect(app.host.calls().some(c=>(c.data as any)?.method==="desktop.group.select")).toBe(false);await app.press("id:proxy-新加坡 03");await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==="desktop.group.select"));
});
test("desktop proxy mode and bulk testing stay explicit",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-proxies");await app.waitFor("id:group-节点选择");await app.press("id:proxy-mode-global");await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==="desktop.mode.set"&&(c.data as any)?.params?.mode==="global"));await app.waitFor("id:group-GLOBAL");await app.press("id:proxies-overflow");await app.press("id:proxies-overflow-test-all");await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==="desktop.node.delay"&&(c.data as any)?.params?.name==="香港 01"));await app.press("id:proxy-mode-direct");await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==="desktop.mode.set"&&(c.data as any)?.params?.mode==="direct"));await app.waitFor("text:当前为直连模式 · 所有流量直接连接。你仍可在下方管理节点，切换到规则或全局模式后可选择出口。");
});
test("failed desktop subscription imports preserve editable draft",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(true),width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-subs");await app.press("id:add-profile");await app.type("id:profile-url","https://example.invalid/bad.yaml");await app.press("text:添加");await app.waitFor("text:Download failed; draft retained.");expect(app.value("id:profile-url")).toBe("https://example.invalid/bad.yaml");
});
test("a helper restart during startup never leaves a stale EOF banner",async()=>{
 const dispatch=desktopFixtureTransport();let failures=2;
 const host={handlers:{"desktop.window.dirty":()=>{},"desktop.dispatch":async(value:unknown)=>{const request=value as {method:string;params:any};if(request.method==="desktop.snapshot"&&failures>0){failures--;throw new Error("transport: EOF");}return {result:await dispatch(request.method,request.params)};}}};
 const app=await open("../../Desktop.tsx",{host,width:840,height:560,locale:"zh-CN",clock:{}});
 await app.waitFor("text:桌面服务正在重新连接；这项操作没有生效，请稍后重试。");
 await app.wait(1500);
 expect(app.shows("text:桌面服务正在重新连接；这项操作没有生效，请稍后重试。")).toBe(true);
 expect(app.shows("text:EOF")).toBe(false);
 expect(app.texts()).toContain("概览");
});
test("connection search and closing a connection use its stable id",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-conns");await app.type("id:connections-search","youtube");await app.press("id:connection-conn-1");await app.press("text:断开连接");await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==="desktop.connections.close"&&(c.data as any)?.params?.id==="conn-1"));
});
test("desktop search clear restores the full connection list",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-conns");await app.type("id:connections-search","youtube");expect(app.texts()).not.toContain("download.example.com");await app.press("id:connections-search-clear");await app.waitFor("text:download.example.com");expect(app.value("id:connections-search")).toBe("");
});
test("proxy diff does not freeze credentials and marks explicit removals",()=>{expect(mergeDiff({password:"old",tls:{enabled:true,sni:"before"}},{password:"old",tls:{enabled:true}})).toEqual({tls:{sni:null}});});
test("desktop navigation retains searches and an unfinished import draft",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-proxies");await app.type("id:proxy-search","Tokyo");await app.press("id:desktop-nav-logs");await app.press("id:desktop-nav-proxies");expect(app.value("id:proxy-search")).toBe("Tokyo");await app.press("id:desktop-nav-subs");await app.press("id:add-profile");await app.type("id:profile-url","https://example.invalid/unfinished.yaml");await app.keyboard.press("mod+1");await app.keyboard.press("mod+2");expect(app.value("id:profile-url")).toBe("https://example.invalid/unfinished.yaml");
});
test("rapid navigation reversals persist the final layout and preserve the page",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-proxies");await app.type("id:proxy-search","Tokyo");await Promise.all([app.keyboard.press("mod+\\"),app.keyboard.press("mod+\\"),app.keyboard.press("mod+\\")]);await app.waitUntil(()=>app.host.calls().filter(c=>(c.data as any)?.method==="desktop.prefs.save").length===3);const writes=app.host.calls().filter(c=>(c.data as any)?.method==="desktop.prefs.save");expect((writes[2].data as any).params.prefs.sidebarCollapsed).toBe(true);expect(app.value("id:proxy-search")).toBe("Tokyo");
});
test("a reversal keeps the newer sidebar animation active",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN",clock:{}});
 await app.waitFor("id:desktop-toggle-sidebar");
 const first=app.press("id:desktop-toggle-sidebar");
 await app.clock!.runFor(80);
 const second=app.press("id:desktop-toggle-sidebar");
 await Promise.all([first,second]);
 await app.clock!.runFor(80);
 await app.clock!.runFor(260);
 await app.press("id:desktop-nav-logs");
 await app.waitFor("id:logs-search");
});
test("reduced motion keeps desktop layout controls usable",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN",reducedMotion:true});await app.press("id:desktop-toggle-sidebar");await app.press("id:desktop-nav-logs");await app.type("id:logs-search","DNS");expect(app.value("id:logs-search")).toBe("DNS");
});
test("the sidebar toggle settles before navigation returns",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN",clock:{}});
 await app.waitFor("id:desktop-toggle-sidebar");
 await app.press("id:desktop-toggle-sidebar");
 await app.clock!.runFor(300);
 expect(app.enabled("id:desktop-nav-logs")).toBe(true);
 await app.press("id:desktop-nav-logs");
 await app.waitFor("id:logs-search");
});
test("the overview stays visible while the sidebar moves",async()=>{
  const app=await open("../../Desktop.tsx",{host:host(),width:1060,height:720,locale:"zh-CN",clock:{}});
  await app.waitFor("id:desktop-content");
  await app.press("id:desktop-toggle-sidebar");
  await app.clock!.runFor(80);
  expect(app.texts()).toContain("概览");
  expect(app.shows("id:desktop-content")).toBe(true);
  await app.clock!.runFor(300);
  expect(app.shows("id:desktop-content")).toBe(true);
});
test("the settled title-bar brand stays mounted across repeated sidebar toggles",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN",clock:{}});
 await app.waitFor("id:desktop-brand");
 expect(app.count("id:desktop-brand")).toBe(1);
 for(const step of [80,80,240])await app.clock!.runFor(step);
 expect(app.count("id:desktop-brand")).toBe(1);
 await app.press("id:desktop-toggle-sidebar");
 await app.clock!.runFor(360);
 expect(app.count("id:desktop-brand")).toBe(1);
 await app.press("id:desktop-toggle-sidebar");
 await app.clock!.runFor(360);
 expect(app.count("id:desktop-brand")).toBe(1);
});
test("native titlebar controls, brand, navigation and status never overlap",()=>{
 for(const inset of [0,80,100])for(const width of [840,1060])for(const labels of [[25,25,25,25,25,25,25,25],[56,44,43,76,32,31,28,47]]) {
  const l=navigationLayout(width,inset,labels,48,76);
  expect(l.leading).toBeGreaterThan(inset+24+6);
  expect(l.toggle+20).toBeLessThan(l.left);
  expect(l.left+l.width+8).toBeLessThan(l.statusLeft);
  expect(l.statusLeft+11+76).toBeLessThan(width);
 }
});
test("switch thumbs travel across their tracks",()=>{
 expect(switchThumbTransform(false)).toBe("none");
 expect(switchThumbTransform(true)).toBe("translateX(16px)");
});
test("the title-bar brand keeps the established 30-to-24 and 15-to-13 travel",()=>{
 const travel=brandInterpolation(80,38);
 expect(travel.x).toEqual([20,88]);
 expect(travel.y).toEqual([53,7]);
 expect(travel.iconScale).toEqual([1,24/30]);
 expect(travel.textScale).toEqual([1,13/15]);
 expect(travel.textShiftX).toEqual([0,-10]);
 expect(travel.textShiftY).toEqual([0,-3]);
 const to=brandLayout(80,38,true);
 expect({iconLeft:travel.x[1],iconTop:travel.y[1],iconSize:30*travel.iconScale[1],textLeft:travel.x[1]+30+10+travel.textShiftX[1],textCenter:travel.y[1]+15+travel.textShiftY[1],textSize:15*travel.textScale[1]}).toEqual({iconLeft:to.left,iconTop:to.top,iconSize:to.icon,textLeft:to.left+to.icon+to.gap,textCenter:to.top+to.icon/2,textSize:to.text});
});
test("the flying navigation geometry aligns both sidebar and compact titlebar endpoints",()=>{
 for(const labels of [[25,25,25,25,25,25,25,25],[56,44,43,76,32,31,28,47]]){
  for(const width of [840,1060]){
   const layout=navigationLayout(width,80,labels,48,76);
   for(let index=0;index<labels.length;index++){
    const expectedTop=38+62+index*38+(index===7?12:0);
    const compactLeft=layout.left+layout.widths.slice(0,index).reduce((sum,w)=>sum+w+2,0);
    const compactTop=(38-30)/2;
    const geom=navFlightGeometry(38,layout,index);
    expect(geom.pill).toEqual({startX:8,startY:expectedTop,startW:167,startH:36,endX:compactLeft,endY:compactTop,endW:layout.widths[index],endH:30});
    expect(geom.item.rowLeft).toBe(21);
    expect(geom.item.startTextX).toBe(48);
    expect(geom.item.startY).toBe(expectedTop);
    expect(geom.item.endY+18).toBe(compactTop+15);
    expect(geom.item.endTextX).toBe(compactLeft+layout.padding+0.5);
   }
  }
 }
});
test("first close cancels without hiding and persists acknowledgment before backgrounding",async()=>{
 const h=host();(h.handlers as Record<string,any>)["desktop.window.close"]=()=>({ok:true});
 const app=await open("../../Desktop.tsx",{host:h,width:840,height:560,locale:"zh-CN"});
 await app.host.send("desktop.event",{kind:"closeRequested"});await app.waitFor("id:desktop-close-background");await app.press("text:取消");expect(app.host.calls().some(c=>c.name==="desktop.window.close")).toBe(false);
 await app.host.send("desktop.event",{kind:"closeRequested"});await app.press("id:desktop-close-background");await app.waitUntil(()=>app.host.calls().some(c=>c.name==="desktop.window.close"));
 const calls=app.host.calls(),ack=calls.findIndex(c=>(c.data as any)?.method==="desktop.prefs.save"&&(c.data as any)?.params?.prefs?.closeToTrayAcknowledged===true),close=calls.findIndex(c=>c.name==="desktop.window.close");expect(ack).toBeGreaterThan(-1);expect(close).toBeGreaterThan(ack);
});
test("exit changes do not animate again on identical snapshots",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});await app.waitFor("text:香港 01");await app.press("text:直连");await app.waitFor("text:所有请求直接连接");await app.wait(1200);expect(app.texts()).not.toContain("香港 01");expect(app.texts()).toContain("直连");
});
test("a running local configuration can switch proxies without a saved profile",async()=>{
 const h=host(),dispatch=h.handlers["desktop.dispatch"];h.handlers["desktop.dispatch"]=async(value:unknown)=>{const result=await dispatch(value);if((value as any).method==="desktop.snapshot")(result.result as any).activeProfile="";return result;};
 const app=await open("../../Desktop.tsx",{host:h,width:840,height:560,locale:"zh-CN"});await app.waitFor("id:overview-route-action");expect(app.enabled("id:overview-route-action")).toBe(true);await app.press("id:overview-route-action");await app.waitFor("id:proxy-search");
});
test("empty traffic history explains that it is waiting for real samples",async()=>{
 const h=host(),dispatch=h.handlers["desktop.dispatch"];h.handlers["desktop.dispatch"]=async(value:unknown)=>{const result=await dispatch(value);if((value as any).method==="desktop.snapshot"){(result.result as any).history=[];(result.result as any).status.traffic.stale=true;}return result;};
 const app=await open("../../Desktop.tsx",{host:h,width:840,height:560,locale:"zh-CN"});await app.waitFor("text:等待真实流量采样");expect(app.texts()).toContain("—");
});
test("desktop logs tolerate incomplete entries while the page settles",async()=>{
 const h=host(),dispatch=h.handlers["desktop.dispatch"];h.handlers["desktop.dispatch"]=async(value:unknown)=>{const result=await dispatch(value);if((value as any).method==="desktop.snapshot")(result.result as any).logs=[null,{}, {at:"2026-11-07T08:00:00Z",text:"partial log"}];return result;};
 const app=await open("../../Desktop.tsx",{host:h,width:840,height:560,locale:"zh-CN"});await app.press("id:desktop-nav-logs");await app.waitFor("id:logs-list");expect(app.texts()).toContain("partial log");
});
test("a failed first-close preference save keeps the window open",async()=>{
 const h=host(),dispatch=h.handlers["desktop.dispatch"];h.handlers["desktop.dispatch"]=async(value:unknown)=>{if((value as any).params?.prefs?.closeToTrayAcknowledged)return {error:{message:"Could not save preferences."}} as any;return dispatch(value);};(h.handlers as Record<string,any>)["desktop.window.close"]=()=>({ok:true});
 const app=await open("../../Desktop.tsx",{host:h,width:840,height:560,locale:"zh-CN"});await app.host.send("desktop.event",{kind:"closeRequested"});await app.press("id:desktop-close-background");await app.waitFor("text:Could not save preferences.");expect(app.host.calls().some(c=>c.name==="desktop.window.close")).toBe(false);expect(app.enabled("id:desktop-close-background")).toBe(true);
});
test("the host receives only boolean dirty transitions and retains a hidden-page draft",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});app.onDialog(()=>"放弃更改");await app.press("id:desktop-nav-subs");await app.press("id:add-profile");await app.type("id:profile-url","https://example.invalid/secret-profile-token");await app.keyboard.press("mod+8");
 const dirtyPosts=()=>app.host.posts().filter(v=>v.name==="desktop.window.dirty");expect(dirtyPosts().map(v=>v.data)).toEqual([{dirty:false},{dirty:true}]);expect(JSON.stringify(dirtyPosts())).not.toContain("secret-profile-token");
 await app.keyboard.press("mod+2");expect(app.value("id:profile-url")).toBe("https://example.invalid/secret-profile-token");await app.press("text:取消");await app.waitUntil(()=>(dirtyPosts().at(-1)?.data as any)?.dirty===false);expect(dirtyPosts().map(v=>v.data)).toEqual([{dirty:false},{dirty:true},{dirty:false}]);
});

test("desktop proxies 3-tier responsive inspector collapses group rail at 1060x720 and uses single-layer modal at 840x560",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:1060,height:720,locale:"zh-CN"});
 await app.press("id:desktop-nav-proxies");await app.waitFor("id:edit-proxy-香港 01");
 // Rail visible when inspector closed
 expect(app.shows("id:proxies-group-rail")).toBe(true);
 // Open inline inspector -> contentWidth = 1060 - 184 = 876 (800..959) -> rail auto-collapses to Select!
 await app.press("id:edit-proxy-香港 01");await app.waitFor("id:proxy-inline-inspector");
 expect(app.shows("id:proxies-collapsed-group-bar")).toBe(true);
 expect(app.shows("id:proxies-group-rail")).toBe(false);
 // Close inspector -> rail restores
 await app.press("id:proxy-inspector-close");await app.waitFor("id:proxies-group-rail");
 // Narrow viewport 840x560 -> contentWidth = 656 < 800 -> degrades to single-layer Modal
 await app.setViewport(840,560);
 await app.press("id:edit-proxy-香港 01");await app.waitFor("id:proxy-inspector-modal");
 await app.press("id:proxy-inspector-modal-close");
});

test("desktop quick add node parses VPS URI and saves via AppendMembers or createLocal at 0 profiles",async()=>{
 const h=host(),dispatch=h.handlers["desktop.dispatch"];
 h.handlers["desktop.dispatch"]=async(value:unknown)=>{
  const r=value as {method:string;params:any};
  const res=await dispatch(value);
  if(r.method==="desktop.snapshot"){const s={...(res.result as any),profiles:[],activeProfile:"",groups:[]};return {result:s};}
  return res;
 };
 const app=await open("../../Desktop.tsx",{host:h,width:1060,height:720,locale:"zh-CN"});
 await app.press("id:desktop-nav-proxies");await app.waitFor("id:add-proxy-btn");
 await app.press("id:add-proxy-btn");await app.waitFor("id:quick-add-paste-input");
 await app.type("id:quick-add-paste-input","vless://11111111-2222-3333-4444-555555555555@vps.example.org:443#MyVPS");
 await app.waitFor("text:MyVPS");
 await app.press("id:quick-add-node-save");
 await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==="desktop.profiles.createLocal"));
});

test("desktop subscriptions shows quota bar, live aggregate preview and overlay pill navigation",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:1060,height:720,locale:"zh-CN"});
 await app.press("id:desktop-nav-subs");await app.waitFor("id:quota-bar-daily");
 expect(app.shows("id:update-all-profiles")).toBe(true);
 // Active profile overlay pill navigates to Proxies filtered to local & edited
 await app.press("id:overlay-pill-daily");await app.waitFor("id:desktop-proxies");
 // Back to subs -> test inactive overlay pill opens targeted proxy manager modal
 await app.press("id:desktop-nav-subs");await app.waitFor("id:overlay-pill-backup");
 await app.press("id:overlay-pill-backup");await app.waitFor("id:profile-proxy-manager-dialog");
 await app.press("id:profile-proxy-manager-close");
 // Live aggregate preview with includeYaml: false
 await app.press("id:add-aggregate");await app.waitFor("id:aggregate-preview-panel");
 await app.press("id:agg-source-daily");
 await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==="desktop.profiles.aggregatePreview"&&(c.data as any)?.params?.includeYaml===false));
 await app.waitFor("id:aggregate-preview-stats");
});
test("desktop subscription export downloads backend-exported YAML from row and settings",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:1060,height:720,locale:"zh-CN"});
 await app.press("id:desktop-nav-subs");await app.waitFor("id:quota-bar-daily");
 await app.press("id:export-profile-daily");
 await app.waitUntil(()=>app.host.calls().some(c=>c.name==="desktop.file.save"));
 const save=app.host.calls().find(c=>c.name==="desktop.file.save")!;
 expect((save.data as any).kind).toBe("profile");
 expect(String((save.data as any).name).endsWith(".yaml")).toBe(true);
 expect(String((save.data as any).content)).toContain("MATCH,DIRECT");
 expect(app.host.calls().some(c=>(c.data as any)?.method==="desktop.profiles.export"&&(c.data as any)?.params?.id==="daily")).toBe(true);
 await app.waitFor("text:配置已导出");
 await app.press("id:edit-profile-daily");await app.waitFor("id:profile-edit-dialog");
 expect(app.shows("id:export-profile-settings")).toBe(true);
 await app.press("text:查看导出内容");await app.waitFor("text:导出文件预览（含本地节点与修改，只读）");
});
test("desktop single-node export copies share URI, exports YAML, and avoids nested modal at 840x560",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,locale:"zh-CN"});
 await app.press("id:desktop-nav-proxies");
 await app.waitFor("id:proxy-menu-香港 01");
 await app.press("id:proxy-menu-香港 01");
 await app.press("id:proxy-menu-香港 01-export");
 await app.waitFor("id:node-export-modal");
 await app.waitFor("id:node-export-uri-preview");
 await app.press("id:node-export-copy");
 await app.waitUntil(()=>app.host.calls().some(c=>c.name==="desktop.clipboard.write"));
 const clip=app.host.calls().find(c=>c.name==="desktop.clipboard.write")!;
 expect(String((clip.data as any).text)).toContain("://");
 await app.press("id:node-export-tab-yaml");
 await app.waitFor("id:node-export-yaml-preview");
 await app.press("id:node-export-save-yaml");
 await app.waitUntil(()=>app.host.calls().some(c=>c.name==="desktop.file.save"));
 const save=app.host.calls().find(c=>c.name==="desktop.file.save")!;
 expect(String((save.data as any).name).endsWith(".yaml")).toBe(true);
 expect(String((save.data as any).content)).toContain("proxies:");
 await app.press("id:node-export-modal-close");
 await app.waitUntil(()=>!app.shows("id:node-export-modal"));
 // Exporting from the narrow modal inspector closes the inspector first (no nested modal)
 await app.press("id:edit-proxy-香港 01");
 await app.waitFor("id:proxy-inspector-modal");
 await app.press("id:inspector-export-node");
 await app.waitFor("id:node-export-modal");
 expect(app.shows("id:proxy-inspector-modal")).toBe(false);
});
test("native tab lists support focused arrows and Home and End",async()=>{
 const app=await open("../../Desktop.tsx",{host:host(),width:840,height:560,platform:"macos",locale:"zh-CN"});
 await app.keyboard.press("tab");await app.keyboard.press("right");await app.waitFor("text:所有请求使用全局策略");await app.keyboard.press("end");await app.waitFor("text:所有请求直接连接");await app.keyboard.press("home");await app.waitFor("text:节点选择 · 手动选择");
 await app.keyboard.press("shift+tab");await app.keyboard.press("shift+tab");await app.keyboard.press("down");await app.waitFor("id:desktop-profiles");await app.keyboard.press("end");await app.waitFor("text:偏好自动保存；网络与测试设置确认后应用");await app.keyboard.press("home");await app.waitFor("id:desktop-overview");
});

test("desktop node editor supports Reality ML-KEM-768 toggle and preserves unknown nested option sub-keys", async () => {
  const form = extractNodeForm({
    name: "VLESS-PQ",
    type: "vless",
    server: "pq.example.com",
    port: 443,
    options: {
      type: "vless",
      uuid: "11111111-2222-3333-4444-555555555555",
      tls: true,
      servername: "sni.example.com",
      network: "ws",
      "reality-opts": {
        "public-key": "pk-abc",
        "short-id": "ab12",
        "support-x25519mlkem768": true,
        "spider-x": "/test",
      },
      "ws-opts": {
        path: "/ws",
        headers: { Host: "cdn.example.com", "User-Agent": "CustomUA" },
        "max-early-data": 2048,
      },
    },
  });
  expect(form.realitySupportX25519Mlkem768).toBe(true);
  const built = buildNodeValue({ ...form, wsPath: "/v2" });
  expect(built.options["reality-opts"]).toEqual({
    "public-key": "pk-abc",
    "short-id": "ab12",
    "support-x25519mlkem768": true,
    "spider-x": "/test",
  });
  expect(built.options["ws-opts"]).toEqual({
    path: "/v2",
    headers: { Host: "cdn.example.com", "User-Agent": "CustomUA" },
    "max-early-data": 2048,
  });

  // Turning off ML-KEM-768 omits support-x25519mlkem768 while preserving unknown spider-x
  const builtOff = buildNodeValue({ ...form, realitySupportX25519Mlkem768: false });
  expect(builtOff.options["reality-opts"]).toEqual({
    "public-key": "pk-abc",
    "short-id": "ab12",
    "spider-x": "/test",
  });

  // Unknown grpc-opts & h2-opts sub-keys survive editing
  const grpcForm = extractNodeForm({
    name: "GRPC", type: "vless", server: "g.example.com", port: 443,
    options: { type: "vless", uuid: "u1", tls: true, network: "grpc", "grpc-opts": { "grpc-service-name": "svc", "idle-timeout": 30 } },
  });
  expect(buildNodeValue({ ...grpcForm, grpcServiceName: "svc2" }).options["grpc-opts"]).toEqual({
    "grpc-service-name": "svc2",
    "idle-timeout": 30,
  });
  const h2Form = extractNodeForm({
    name: "H2", type: "vless", server: "h2.example.com", port: 443,
    options: { type: "vless", uuid: "u2", tls: true, network: "h2", "h2-opts": { path: "/h2", host: ["h.example.com"], "keep-alive": true } },
  });
  expect(buildNodeValue(h2Form).options["h2-opts"]).toEqual({
    path: "/h2",
    host: ["h.example.com"],
    "keep-alive": true,
  });

  // UI toggle in Desktop inspector persists support-x25519mlkem768: true
  const app = await open("../../Desktop.tsx", { host: host(), width: 1060, height: 720, locale: "zh-CN" });
  await app.press("id:desktop-nav-proxies");
  await app.waitFor("id:edit-proxy-自建 VPS 节点");
  await app.press("id:edit-proxy-自建 VPS 节点");
  await app.waitFor("id:inspector-node-transport-toggle");
  await app.press("id:inspector-node-transport-toggle");
  await app.waitFor("id:inspector-node-reality-mlkem");
  await app.press("id:inspector-node-reality-mlkem");
  await app.press("text:保存并应用");
  await app.waitUntil(() => app.host.calls().some(c => (c.data as any)?.method === "desktop.proxies.save"));
  const saveCall = app.host.calls().find(c => (c.data as any)?.method === "desktop.proxies.save");
  const savedNode = (saveCall?.data as any)?.params?.edits?.nodes?.find((n: any) => n.name === "自建 VPS 节点");
  expect(savedNode?.options?.["reality-opts"]?.["support-x25519mlkem768"]).toBe(true);
});

test("proxies page refreshes editor metadata when active profile gets a new local node outside ProxiesPage", async () => {
  const dispatch = desktopFixtureTransport("zh-Hans");
  let snapshotCache: any = null;
  let editorCache: any = null;
  let editorCalls = 0;

  const ensureInit = async () => {
    if (snapshotCache) return;
    snapshotCache = await dispatch("desktop.snapshot");
    editorCache = await dispatch("desktop.proxies.editor", { id: "daily" });
  };

  const app = await open("../../Desktop.tsx", {
    host: {
      params: { page: "proxies" },
      handlers: {
        "desktop.window.dirty": () => {},
        "desktop.dispatch": async (data: unknown) => {
          await ensureInit();
          const req = data as { method: string; params: any };
          if (req.method === "desktop.snapshot") {
            return { result: JSON.parse(JSON.stringify(snapshotCache)) };
          }
          if (req.method === "desktop.proxies.editor") {
            editorCalls++;
            return { result: JSON.parse(JSON.stringify(editorCache)) };
          }
          return { result: (await dispatch(req.method, req.params)) ?? {} };
        },
      },
    },
    width: 1060,
    height: 720,
    platform: "macos",
    locale: "zh-CN",
  });

  await app.waitFor("id:desktop-proxies");
  await app.waitUntil(() => editorCalls >= 1);
  const callsBefore = editorCalls;

  // Switch away to Subscriptions, then simulate appending "vps (2)" to the SAME active profile.
  await app.press("id:desktop-nav-subs");
  await app.waitFor("id:desktop-profiles");

  const active = snapshotCache.profiles.find((p: any) => p.id === snapshotCache.activeProfile);
  active.localNodeCount = (active.localNodeCount ?? 0) + 1;
  active.nodeCount = (active.nodeCount ?? 0) + 1;
  const firstGroup = snapshotCache.groups.find((g: any) => !g.hidden && g.name !== "GLOBAL");
  firstGroup.members.push({ name: "vps (2)", type: "Vless", delay: 0, delayKnown: true });
  editorCache.nodes.push({
    source: "",
    localId: "loc-vps-2",
    name: "vps (2)",
    type: "vless",
    server: "107.172.58.97",
    port: 443,
    edited: false,
    missing: false,
    options: { type: "vless", uuid: "u-vps-2", tls: true },
  });

  await app.press("id:desktop-nav-proxies");
  await app.waitFor("id:edit-proxy-vps (2)");
  expect(editorCalls).toBeGreaterThan(callsBefore);
  await app.press("id:proxy-menu-vps (2)");
  await app.waitFor("text:删除节点");
  expect(app.shows("text:删除节点")).toBe(true);
});

test("macOS settings omit Dock visibility until runtime activation policy is supported", async () => {
  const app = await open("../../Desktop.tsx", { host: host(), width: 840, height: 560, platform: "macos", locale: "zh-CN" });
  await app.press("id:desktop-nav-settings");
  await app.waitFor("text:启动与行为");
  expect(app.texts()).not.toContain("显示程序坞图标");
  await app.press("text:编辑快捷键");
  await app.waitFor("text:例如 Cmd+Shift+G。留空以禁用；快捷键不能重复。");
  await app.press("text:关闭");
  await app.press("text:维护");
  await app.waitFor("text:在访达中打开");
});
