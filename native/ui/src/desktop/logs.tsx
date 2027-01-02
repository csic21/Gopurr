import { computed, List, Text, View, signal, windowSize } from "nsh";
import type { ReadonlyListSource } from "nsh";
import { colors } from "../theme";
import { tr } from "../i18n";
import { nativeCall } from "./client";
import { Action, Empty, Heading, Label, Modal, Row, SearchField, Select, elevation, fmtTime, tint } from "./ui";
import type { PageProps } from "./types";

const query=signal(""),level=signal("all"),paused=signal(false),frozen=signal<LogEntry[]>([]),confirm=signal(false);
type LogEntry={key:string;at:string;level:string;levelLower:string;text:string;searchText:string;displayTime:string};

const MAX_TIME_CACHE = 512;
const timeCache = new Map<string, string>();
const normalizedByRef = new WeakMap<object, LogEntry>();
let nextLogKey = 1;

function formatLogTime(at: string): string {
  if (!at) return "";
  const cached = timeCache.get(at);
  if (cached !== undefined) return cached;
  const formatted = new Date(at).toLocaleTimeString();
  if (timeCache.size >= MAX_TIME_CACHE) {
    const oldest = timeCache.keys().next().value;
    if (oldest !== undefined) timeCache.delete(oldest);
  }
  timeCache.set(at, formatted);
  return formatted;
}

function stableRawKey(entry: any): string {
  const rawSeq = entry?.seq ?? entry?.Seq;
  if (rawSeq !== undefined && rawSeq !== null && rawSeq !== "" && Number(rawSeq) > 0) {
    return "seq-" + String(rawSeq);
  }
  const rawId = entry?.id;
  if (rawId !== undefined && rawId !== null && String(rawId) !== "") {
    return "id-" + String(rawId);
  }
  return "log-" + String(nextLogKey++);
}

const normalize = (entry: any): LogEntry => {
  if (entry && typeof entry === "object") {
    const cached = normalizedByRef.get(entry);
    if (cached) return cached;
  }
  const at = typeof entry?.at === "string" ? entry.at : "";
  const entryLevel = typeof entry?.level === "string" && entry.level ? entry.level : "debug";
  const levelLower = entryLevel.toLowerCase();
  const text = typeof entry?.text === "string" ? entry.text : String(entry?.text ?? "");
  const normalized: LogEntry = {
    key: stableRawKey(entry),
    at,
    level: entryLevel,
    levelLower,
    text,
    searchText: levelLower + " " + text.toLowerCase(),
    displayTime: formatLogTime(at),
  };
  if (entry && typeof entry === "object") {
    normalizedByRef.set(entry, normalized);
  }
  return normalized;
};

function readSourceAt(src: readonly LogEntry[] | ReadonlyListSource<LogEntry>, index: number): LogEntry {
  return Array.isArray(src) ? src[index] : (src as ReadonlyListSource<LogEntry>).at(index);
}

class LogListSource implements ReadonlyListSource<LogEntry> {
  readonly items: readonly LogEntry[];
  readonly length: number;

  constructor(items: readonly LogEntry[]) {
    this.items = items;
    this.length = items.length;
  }

  at(index: number): LogEntry {
    return this.items[index];
  }

  spliceFrom(previous: readonly LogEntry[] | ReadonlyListSource<LogEntry>): readonly [at: number, removed: number, inserted: number] | undefined {
    const prevLen = previous.length;
    const nextLen = this.length;
    if (prevLen === 0) return undefined;
    const minLen = Math.min(prevLen, nextLen);
    let prefix = 0;
    while (prefix < minLen && readSourceAt(previous, prefix) === this.items[prefix]) {
      prefix++;
    }
    if (prefix === prevLen && prevLen === nextLen) return [0, 0, 0];
    let suffix = 0;
    const maxSuffix = minLen - prefix;
    while (suffix < maxSuffix && readSourceAt(previous, prevLen - 1 - suffix) === this.items[nextLen - 1 - suffix]) {
      suffix++;
    }
    const removed = prevLen - prefix - suffix;
    const inserted = nextLen - prefix - suffix;
    if (prefix === 0 && suffix === 0) return undefined;
    return [prefix, removed, inserted];
  }
}

const EMPTY_LOG_SOURCE = new LogListSource([]);

const levelToneClass=(value:string)=>value==="error"?"text-danger":value==="warning"?"text-warn":value==="info"?"text-muted":"text-faint";
const levelDotClass=(value:string)=>value==="error"?"bg-danger":value==="warning"?"bg-warn":value==="info"?"bg-muted":"bg-faint";
const levelRail=(value:string)=>value==="error"?tint(colors().danger,"a6"):value==="warning"?tint(colors().warn,"a6"):"transparent";

/** A console rather than a table: one surface, a quiet filter bar and hairline rows. */
export function LogsPage(p:PageProps) {
  const compact=()=>windowSize().width<960||windowSize().height<660;
  const all=computed((previous:LogEntry[]|undefined):LogEntry[]=>{
    if(paused()) return frozen();
    const raw=p.snapshot().logs??[];
    if(!raw.length) return [];
    const out=new Array<LogEntry>(raw.length);
    let same=!!previous&&previous.length===raw.length;
    for(let i=0;i<raw.length;i++){
      const entry=normalize(raw[i]);
      out[i]=entry;
      if(same&&previous![i]!==entry) same=false;
    }
    return same?previous!:out;
  });
  const filtered=computed(():LogEntry[]=>{
    const lv=level();
    const q=query().toLowerCase();
    const list=all();
    if(lv==="all"&&!q) return list;
    return list.filter(v=>(lv==="all"||v.levelLower===lv)&&(!q||v.searchText.includes(q)));
  });
  const filteredSource=computed((previous:LogListSource|undefined):LogListSource=>{
    const list=filtered();
    if(!list.length) return EMPTY_LOG_SOURCE;
    if(previous&&previous.items===list) return previous;
    return new LogListSource(list);
  });
  const body=()=>filtered().map(v=>fmtTime(v.at)+" ["+v.level+"] "+v.text).join("\n");
  const filtering=()=>!!query().trim()||level()!=="all";
  const reset=()=>{query.set("");level.set("all");};
  const pause=()=>{if(!paused()){frozen.set([...all()]);paused.set(true);}else{paused.set(false);frozen.set([]);}};
  return <View testID="desktop-logs" class="flex-1 min-w-0 min-h-0">
    <View class={`flex-1 min-w-0 min-h-0 ${compact() ? "px-4 pt-[10px] pb-[10px] gap-2" : "px-6 pt-5 pb-4 gap-[14px]"}`}>
    <Heading title={tr("日志","Logs")} description={tr("内核运行记录与网络事件","Kernel activity and network events")}/>
    <View class="flex-1 min-h-0 rounded-2xl bg-surface border border-border overflow-hidden" style={{boxShadow:elevation("surface")}}>
      <View class={`flex-row items-center gap-2 border-b border-border ${compact() ? "px-3 min-h-[46px]" : "px-[14px] min-h-[50px]"}`}>
        <Row gap={8} style={{flex:1,minWidth:0}}><View class="flex-1 min-w-[96px] max-w-[340px]"><SearchField testID="logs-search" value={query()} onChange={v=>query.set(v)} placeholder={tr("搜索日志内容","Search logs")}/></View><Select label={tr("日志等级","Log level")} value={level()} onChange={v=>level.set(v)} items={[{value:"all",title:tr("全部等级","All levels")},...['debug','info','warning','error','silent'].map(v=>({value:v,title:v}))]}/></Row>
        <Row gap={6} style={{flexShrink:0}}>
          <Action label={paused()?tr("继续","Resume"):tr("暂停","Pause")} onPress={pause}/>
          <Action label={tr("复制","Copy")} disabled={!filtered().length} onPress={()=>void p.run("copy-logs",()=>nativeCall("desktop.clipboard.write",{text:body()}))}/>
          <Action label={tr("导出…","Export…")} disabled={!filtered().length} onPress={()=>void p.run("export-logs",async()=>{const file=await nativeCall("desktop.file.save",{kind:"logs",name:"gopurr-logs.txt"});if(file.path)await p.call("desktop.logs.export",{path:file.path,text:body()});})}/>
          <Action quiet danger label={tr("清空…","Clear…")} onPress={()=>confirm.set(true)}/>
        </Row>
      </View>
      <View class="flex-row items-center h-[32px] min-h-[32px] border-b border-border bg-surface gap-[10px] pl-3 pr-4">
        <View class="w-[2.5px]"/>
        <View class={compact() ? "w-[78px]" : "w-[82px]"}><Text class="text-[10.5px] font-medium tracking-[0.3px] text-faint line-clamp-1">{tr("时间","Time")}</Text></View>
        <View class={compact() ? "w-[58px]" : "w-[64px]"}><Text class="text-[10.5px] font-medium tracking-[0.3px] text-faint line-clamp-1">{tr("等级","Level")}</Text></View>
        <Text class="flex-1 min-w-0 text-[10.5px] font-medium tracking-[0.3px] text-faint line-clamp-1">{tr("消息","Message")}</Text>
      </View>
      <List testID="logs-list" each={filteredSource()} keyExtractor={(v:LogEntry)=>v.key} maintainVisibleContentPosition={{autoscrollToBottomThreshold:40}} class="flex-1 min-h-0" empty={<View class="flex-1 justify-center"><Empty icon={filtering()?"search":"logs"} title={tr("暂无日志","No logs")} description={filtering()?tr("没有日志匹配当前条件。","No logs match the current filters."):tr("内核事件会显示在这里。","Kernel events appear here.")} action={filtering()?()=><Action label={tr("重置筛选","Reset filters")} onPress={reset}/>:undefined}/></View>}>
        {entry=><View class="flex-row items-start border-b border-grid bg-surface hover:bg-hover gap-[10px] pl-3 pr-4 py-2 min-h-[36px] transition-[background-color,border-color] duration-[120ms] ease-out">
          <View class="w-[2.5px] self-stretch my-[2px] rounded-[2px]" style={{backgroundColor:levelRail(entry().level)}}/>
          <View class={`${compact() ? "w-[78px]" : "w-[82px]"} pt-[2px]`}><Label text={entry().displayTime} muted size={10.5} mono tabular lines={1}/></View>
          <View class={`flex-row items-center gap-[5px] ${compact() ? "w-[58px]" : "w-[64px]"} pt-[2px]`}><View class={`w-[5px] h-[5px] rounded-[2.5px] ${levelDotClass(entry().level)}`}/><Text class={`text-[10.5px] font-semibold line-clamp-1 ${levelToneClass(entry().level)}`}>{entry().level}</Text></View>
          <Text class="flex-1 min-w-0 font-mono text-text text-[12px] leading-[17px]">{entry().text}</Text>
        </View>}
      </List>
      <View class="flex-row items-center justify-between gap-3 border-t border-border h-[30px] min-h-[30px] px-[14px]">
        <Row gap={6} style={{flexShrink:1,minWidth:0}}><If when={paused()}><View class="w-[6px] h-[6px] rounded-[3px] bg-warn"/><Label text={tr("已暂停显示，内核仍在记录","Display paused; the kernel continues logging")} color={colors().warn} size={11.5} lines={1}/></If></Row>
        <Label text={String(filtered().length)+" "+tr("条记录","entries")} muted size={11.5} tabular lines={1}/>
      </View>
    </View>
    </View>
    <Modal title={tr("清空日志？","Clear logs?")} open={confirm()} onClose={()=>confirm.set(false)} footer={()=><Row justify="flex-end"><Action label={tr("取消","Cancel")} onPress={()=>confirm.set(false)}/><Action danger label={tr("清空","Clear")} onPress={()=>void p.run("clear-logs",async()=>{await p.call("desktop.logs.clear");frozen.set([]);confirm.set(false);})}/></Row>}><Label text={tr("当前日志缓冲区将被清空。需要保留的内容请先导出。","The current log buffer will be cleared. Export any entries you need first.")}/></Modal>
  </View>;
}
