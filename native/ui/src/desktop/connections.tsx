import { PressableRow , tint } from "./ui";
import { colorScheme, computed, List, Scroll, Text, View, signal, windowSize } from "nsh";

import { colors } from "../theme";
import { tr } from "../i18n";
import { nativeCall } from "./client";
import { Action, Empty, Heading, Icon, IconButton, Label, Modal, Panel, Row, SearchField, fmtBytes, fmtTime } from "./ui";
import type { PageProps } from "./types";
import { TooltipBubble } from "./tooltip";

const EMPTY_CONNECTIONS: any[] = [];
const connectionHaystackCache = new WeakMap<object, string>();

function buildConnectionHaystack(c: any): string {
  return [c.host,c.process,c.processPath,c.source,c.destination,c.rule,c.rulePayload,c.chain,...(c.chains??[])].join(" ").toLowerCase();
}

function connectionMatchesCached(c: any, q: string): boolean {
  if (c && typeof c === "object") {
    let hay = connectionHaystackCache.get(c);
    if (hay === undefined) {
      hay = buildConnectionHaystack(c);
      connectionHaystackCache.set(c, hay);
    }
    return hay.includes(q);
  }
  return buildConnectionHaystack(c).includes(q);
}

export function connectionMatches(c:any,query:string):boolean {
  const q=query.trim().toLowerCase();
  if(!q) return true;
  return buildConnectionHaystack(c).includes(q);
}

const query=signal(""),selected=signal<any|null>(null),confirm=signal(false),paused=signal(false),frozen=signal<any[]>([]);
const compact=()=>windowSize().height<660||windowSize().width<960;
const wide=()=>windowSize().width>=1000;
const ruleLine=(c:any)=>(c?.rule||"—")+" "+(c?.rulePayload??"");
const chainLine=(c:any)=>(c?.chains?.length?c.chains:c?.chain?[c.chain]:[]).filter(Boolean).join(" → ")||"—";
const processLine=(c:any)=>[c?.process||c?.source,c?.network&&String(c.network).toUpperCase()].filter(Boolean).join(" · ");

/** Micro labels sit above the rows and carry the column rhythm, never the data. */
function Micro(p:{text:string;align?:"left"|"right"}) {
  return <Text class={`text-[10.5px] font-medium tracking-[0.3px] text-faint line-clamp-1 ${p.align === "right" ? "text-right" : ""}`}>{p.text}</Text>;
}

/** One page-level card: radius, border and lift all come from the shared tokens. */
function Card(p:{children?:any;style?:any}) {
  return <Panel padding={0} gap={0} style={{overflow:"hidden",...p.style}}>{p.children}</Panel>;
}

function DetailValue(p:{label:string;value?:string;mono?:boolean}) {
  return <View class="flex-row items-start gap-[10px]">
    <View class="w-[76px] pt-[1px]"><Label text={p.label} faint size={10.5} weight={500} lines={1}/></View>
    <Text tooltip={<TooltipBubble text={p.value||"—"} />} class={`flex-1 min-w-0 text-[11.5px] leading-4 text-text ${p.mono ? "font-mono" : ""}`} style={p.mono ? undefined : {fontFamily:"system-ui"}}>{p.value||"—"}</Text>
  </View>;
}

function DetailSection(p:{title:string;children?:any}) {
  return <View class="gap-2 pt-3 border-t border-grid">
    <Text class="text-[10.5px] font-semibold tracking-[0.4px] text-faint line-clamp-1">{p.title}</Text>
    <View class="gap-[7px]">{p.children}</View>
  </View>;
}

export function ConnectionsPage(p:PageProps) {
  const all=computed(()=>paused()?frozen():(p.snapshot().connections??EMPTY_CONNECTIONS));
  const filtered=computed(()=>{if(!query().trim())return all();const q=query().trim().toLowerCase();return all().filter((c:any)=>connectionMatchesCached(c,q));});
  const details=computed(()=>{const sel=selected();if(!sel)return null;return all().find((c:any)=>c.id===sel.id)??sel;});
  const sideDetail=()=>!!selected()&&wide();
  const showRouteColumn=()=>!sideDetail()&&windowSize().width>=960;
  const copy=()=>void p.run("copy-connection",()=>nativeCall("desktop.clipboard.write",{text:JSON.stringify(details(),null,2)}));
  const closeConnection=()=>void p.run("close-connection",async()=>{await p.call("desktop.connections.close",{id:details()?.id});selected.set(null);});
  const detailActions=()=><Row justify="space-between"><Action label={tr("复制详情","Copy details")} onPress={copy}/><Action danger label={tr("断开连接","Disconnect")} disabled={!!p.busy()} onPress={closeConnection}/></Row>;
  const detailBody=()=>{const d=details();return <View class="gap-[14px]">
    <View class="gap-1">
      <Text tooltip={<TooltipBubble text={d?.host||d?.destination||tr("未知连接","Unknown connection")} />} class="text-[15px] font-semibold tracking-[-0.25px] text-text line-clamp-2">{d?.host||d?.destination||tr("未知连接","Unknown connection")}</Text>
      <Text class="text-[11.5px] text-muted truncate">{processLine(d)}</Text>
    </View>
    <DetailSection title={tr("连接","Connection")}>
      <DetailValue label={tr("来源","Source")} value={d?.source}/>
      <DetailValue label={tr("目标地址","Destination")} value={d?.destination}/>
      <DetailValue label={tr("进程路径","Process path")} value={d?.processPath} mono/>
      <DetailValue label={tr("建立时间","Started")} value={d?.start?fmtTime(d.start):""}/>
    </DetailSection>
    <DetailSection title={tr("路由","Routing")}>
      <DetailValue label={tr("命中规则","Matched rule")} value={ruleLine(d)}/>
      <DetailValue label={tr("代理链","Proxy chain")} value={chainLine(d)}/>
    </DetailSection>
    <DetailSection title={tr("流量","Traffic")}>
      <Row gap={16}>
        <View class="flex-1 gap-[3px]">
          <Row gap={5}><Icon name="down" size={11} color={colors().down}/><Label text={tr("下行","Download")} faint size={10.5}/></Row>
          <Text class="text-[15px] font-semibold tracking-[-0.2px] text-text tabular-nums line-clamp-1">{fmtBytes(d?.down)}</Text>
        </View>
        <View class="flex-1 gap-[3px]">
          <Row gap={5}><Icon name="up" size={11} color={colors().up}/><Label text={tr("上行","Upload")} faint size={10.5}/></Row>
          <Text class="text-[15px] font-semibold tracking-[-0.2px] text-text tabular-nums line-clamp-1">{fmtBytes(d?.up)}</Text>
        </View>
      </Row>
    </DetailSection>
  </View>;};
  const connectionRow=(item:any)=>{const active=()=>selected()?.id===item().id;return <PressableRow testID={"connection-"+item().id} selected={active()} onPress={()=>selected.set(item())}
    class={`${sideDetail() ? "min-h-[58px]" : "min-h-[52px]"} px-4 py-[6px] transition-[background-color,border-color] duration-[140ms] ease-out focus-visible:outline-2 focus-visible:outline-accent focus-visible:outline-offset-[-2px] ${active() ? "bg-selected" : "bg-surface hover:bg-hover"}`}>
    <View class={`absolute left-1 top-[10px] bottom-[10px] w-[2.5px] rounded-[2px] ${active() ? "bg-accent" : "bg-transparent"}`}/>
    <View class="flex-row items-center gap-3">
      <View class="flex-1 min-w-0 gap-[2px]">
        <Text tooltip={<TooltipBubble text={item().host||item().destination} />} class={`text-[13px] font-medium tracking-[-0.1px] truncate ${active() ? "text-accent" : "text-text"}`}>{item().host||item().destination}</Text>
        <Text tooltip={<TooltipBubble text={processLine(item())} />} class="text-[11px] text-faint truncate">{processLine(item())}</Text>
        <If when={!showRouteColumn()}><Text tooltip={<TooltipBubble text={ruleLine(item())+" → "+chainLine(item())} />} class="text-[10px] text-faint truncate">{ruleLine(item())+" → "+chainLine(item())}</Text></If>
      </View>
      <If when={showRouteColumn()}><View class="w-[200px] gap-[2px]">
        <Text tooltip={<TooltipBubble text={ruleLine(item())} />} class="text-[11.5px] font-medium text-muted truncate">{ruleLine(item())}</Text>
        <Text tooltip={<TooltipBubble text={chainLine(item())} />} class="text-[11px] text-faint truncate">{chainLine(item())}</Text>
      </View></If>
      <View class="w-[72px] items-end"><Row justify="flex-end" gap={4}><Icon name="down" size={11} color={colors().down}/><Text class="text-[12px] font-medium text-text tabular-nums line-clamp-1">{fmtBytes(item().down)}</Text></Row></View>
      <View class="w-[72px] items-end"><Row justify="flex-end" gap={4}><Icon name="up" size={11} color={colors().up}/><Text class="text-[12px] font-medium text-text tabular-nums line-clamp-1">{fmtBytes(item().up)}</Text></Row></View>
    </View>
  </PressableRow>;};
  return <View testID="desktop-connections" class="flex-1 min-h-0">
    <View class={`flex-1 min-h-0 ${compact() ? "px-4 pt-[10px] pb-3 gap-[10px]" : "px-6 pt-5 pb-5 gap-4"}`}>
    <Heading title={tr("连接","Connections")} description={paused()?tr(`已暂停 · ${all().length} 个连接保持快照`,`Paused · ${all().length} connections frozen`):tr(`${all().length} 个活跃连接 · 自动刷新`,`${all().length} active connections · auto-refresh`)} action={()=><Row gap={8}><Action label={paused()?tr("继续更新","Resume"):tr("暂停更新","Pause")} onPress={()=>{if(!paused()){frozen.set([...all()]);paused.set(true);}else{paused.set(false);frozen.set([]);}}}/><Action quiet danger label={tr("断开全部…","Disconnect all…")} disabled={!all().length||!!p.busy()} onPress={()=>confirm.set(true)}/></Row>}/>
    <Row gap={10}>
      <View class={`${compact() ? "w-[260px]" : "w-[320px]"} max-w-full`}><SearchField testID="connections-search" value={query()} onChange={v=>query.set(v)} placeholder={tr("搜索主机、进程、IP、规则或代理链","Search host, process, IP, rule or chain")}/></View>
      <View class="flex-1 min-w-0"/>
      <Label text={tr(`共 ${filtered().length} 条`,`${filtered().length} total`)} muted size={11.5} tabular/>
    </Row>
    <View class="flex-1 flex-row gap-3 min-h-0">
      <If when={filtered().length>0}>
        <Card style={{flex:1,minWidth:0}}>
          <Row style={{height:32,paddingHorizontal:16,gap:12,alignItems:"center",borderBottomWidth:1,borderColor:colors().border}}>
            <View class="flex-1 min-w-0"><Micro text={tr("主机 / 进程","Host / process")}/></View>
            <If when={showRouteColumn()}><View class="w-[200px]"><Micro text={tr("规则 / 出口","Rule / chain")}/></View></If>
            <View class="w-[72px] items-end"><Micro text={tr("下行","Down")} align="right"/></View>
            <View class="w-[72px] items-end"><Micro text={tr("上行","Up")} align="right"/></View>
          </Row>
          <List testID="connections-list" each={filtered()} keyExtractor={(c:any)=>c.id} class="flex-1" separator={<View class="h-[1px] bg-grid"/>}>{connectionRow}</List>
        </Card>
      </If>
      <If when={filtered().length===0}>
        <Card style={{flex:1}}><Empty icon={query()?"search":"conns"} title={query()?tr("没有匹配的连接","No matching connections"):tr("暂无活跃连接","No active connections")} description={query()?tr("换个关键词或清空搜索。","Try another keyword or clear your search."):tr("连接建立后会显示在这里。","Connections appear here as they are established.")} action={()=><If when={!!query()}><Action label={tr("清空搜索","Clear search")} onPress={()=>query.set("")}/></If>}/></Card>
      </If>
      <If when={sideDetail()}>
        <Card style={{width:320}}>
          <Row justify="space-between" gap={8} style={{paddingLeft:14,paddingRight:8,paddingVertical:8,borderBottomWidth:1,borderColor:colors().border}}>
            <Row gap={9} style={{flex:1,minWidth:0}}>
              <View class={`w-[26px] h-[26px] rounded-[8px] items-center justify-center border border-border ${colorScheme() === "dark" ? "" : "bg-hover"}`} style={colorScheme() === "dark" ? {backgroundColor:tint(colors().text,"08")} : undefined}><Icon name="conns" size={14} color={colors().muted}/></View>
              <Label text={tr("连接详情","Connection details")} weight={600} size={13} lines={1}/>
            </Row>
            <IconButton testID="connection-detail-close" icon="x" label={tr("关闭详情","Close details")} onPress={()=>selected.set(null)}/>
          </Row>
          <Scroll class="flex-1" contentClass="px-4 pt-[14px] pb-4">{detailBody()}</Scroll>
          <View class="px-[14px] py-[10px] border-t border-border">{detailActions()}</View>
        </Card>
      </If>
    </View>
    </View>
    <Modal title={tr("连接详情","Connection details")} closeTestID="connection-detail-modal-close" open={!!selected()&&!wide()} onClose={()=>selected.set(null)} width={560} footer={detailActions}>{detailBody()}</Modal>
    <Modal title={tr("断开所有连接？","Disconnect all connections?")} open={confirm()} onClose={()=>confirm.set(false)} footer={()=><Row justify="flex-end" gap={8}><Action label={tr("取消","Cancel")} onPress={()=>confirm.set(false)}/><Action danger label={tr("断开全部","Disconnect all")} onPress={()=>void p.run("close-all",async()=>{await p.call("desktop.connections.closeAll");confirm.set(false);selected.set(null);})}/></Row>}><Label text={tr("现有连接将中断，应用可能自动重新建立连接。","Existing connections will be interrupted. Applications may reconnect automatically.")}/></Modal>
  </View>;
}
