import { cleanup, effect, Scroll, signal, View, windowSize } from 'nsh';
import type { PageProps } from './types';
import { Action, Column, Empty, Feedback, Field, Group, GroupRow, Heading, Label, Modal, Panel, Row, Section, Select as BaseSelect, Tag, Tabs, Toggle, elevation, material, YamlEditor } from './ui';
import { setDesktopDraft, watchDesktopDraft } from './drafts';
import { desktopPlatform, nativeCall, supportsDockVisibility } from './client';
import { tr } from '../i18n';
import { colors } from '../theme';

const clone = <T,>(v:T):T => JSON.parse(JSON.stringify(v));
const errorText = (e:unknown) => e instanceof Error ? e.message : String(e);
export const splitLines = (s:string) => s.split(/\r?\n/).map(v=>v.trim()).filter(v=>v && !v.startsWith('#'));
const choices = (values:string[]) => values.map(value=>({value,title:value}));
const diagStateLabel = (state:string) => ({等待:tr('等待','Pending'),检测中:tr('检测中','Running'),通过:tr('通过','Passed'),失败:tr('失败','Failed'),受限:tr('受限','Restricted'),提示:tr('提示','Note'),跳过:tr('跳过','Skipped')} as Record<string,string>)[state] ?? state;
const diagTone = (state:string):'success'|'danger'|'warn'|'muted' => state==='通过'?'success':state==='失败'?'danger':state==='受限'?'warn':'muted';
const diagDuration = (ns:number) => !(ns>0) ? '' : ns<1e9 ? `${Math.max(1,Math.round(ns/1e6))} ms` : `${(ns/1e9).toFixed(1)} s`;
const diagSiteSummary = (sites:any[],running:boolean) => {
  if(running){
    const done=sites.filter(s=>s.state&&s.state!=='等待'&&s.state!=='检测中').length;
    return done?tr(`${done}/${sites.length} 已检测`,`${done}/${sites.length} checked`):tr('检测中…','Checking…');
  }
  const passed=sites.filter(s=>s.state==='通过').length,restricted=sites.filter(s=>s.state==='受限').length,failed=sites.filter(s=>s.state==='失败').length,skipped=sites.filter(s=>s.state==='跳过').length;
  const parts=[tr(`${passed} 通过`,`${passed} passed`)];
  if(restricted)parts.push(tr(`${restricted} 受限`,`${restricted} restricted`));
  if(failed)parts.push(tr(`${failed} 失败`,`${failed} failed`));
  if(skipped)parts.push(tr(`${skipped} 跳过`,`${skipped} skipped`));
  return parts.join(' · ');
};
function DiagnosticRows(p:{items:any[]}) {
  return <Group><Each of={p.items} key={(item:any)=>item.name}>{(item:any)=><GroupRow gap={12}>
    <View class="flex-1 min-w-0 gap-[2px]"><Label text={item().name} weight={500} size={13}/><If when={!!item().detail}><Label text={item().detail??''} muted size={12} lines={2}/></If></View>
    <View class="flex-row items-center justify-end gap-[10px] shrink-0 min-w-[108px]"><If when={item().duration>0}><Label text={diagDuration(item().duration)} faint size={11} tabular/></If><Tag text={diagStateLabel(item().state)} tone={diagTone(item().state)}/></View>
  </GroupRow>}</Each></Group>;
}
export function FormSelect(p:Parameters<typeof BaseSelect>[0]) {return <Column gap={6}><If when={!!p.label}><Label text={p.label??''} weight={500} size={12}/></If><BaseSelect {...p}/></Column>;}
const Select=FormSelect;
const featureDrafts=new Map<string,{value:any;base:string}>();

/** A grouped setting: title and a quiet explanation on the left, its control on the right. */
export function SettingRow(p:{title:string;description?:string;children?:any;inline?:boolean}) {
  return <GroupRow gap={16} style={{justifyContent:"space-between",paddingVertical:p.inline?0:(windowSize().height<660||windowSize().width<960?6:8),minHeight:p.inline?0:(windowSize().height<660||windowSize().width<960?46:undefined),...(p.inline?{paddingHorizontal:0}:{})}}>
    <View class="flex-1 min-w-[100px] gap-[2px]"><Label text={p.title} weight={500} size={13}/><If when={!!p.description}><Label text={p.description!} muted size={12} lines={2}/></If></View>
    <View class="flex-row items-center gap-2 shrink-0">{p.children}</View>
  </GroupRow>;
}
/**
 * The bottom action bar for settings that keep a draft. On a page it floats as
 * its own surface; inside an editor it keeps a hairline so the scroll stays whole.
 */
export function SaveBar(p:{dirty:boolean;busy:boolean;onSave:()=>void;onDiscard:()=>void;error?:string;notice?:string;floating?:boolean}) {
  const compact=()=>windowSize().height<660||windowSize().width<960;
  const body=()=><View class="gap-[9px]">
    <If when={!!p.error}><Feedback text={p.error!} danger/></If>
    <If when={!!p.notice}><Feedback text={p.notice!}/></If>
    <View class="flex-row items-center justify-between gap-3">
      <View class="flex-row items-center gap-[7px] shrink min-w-0"><If when={!!p.error}><View class="w-[6px] h-[6px] rounded-[3px] bg-danger"/></If><If when={!p.error&&p.dirty}><View class="w-[6px] h-[6px] rounded-[3px] bg-warn"/></If><If when={!p.error&&!p.dirty}><View class="w-[6px] h-[6px] rounded-[3px] bg-success"/></If><Label text={p.dirty?tr('有未保存的更改','Unsaved changes'):tr('已保存','Saved')} size={12} weight={500} lines={1} color={p.dirty?colors().text:colors().muted}/></View>
      <View class="flex-row items-center gap-2 shrink-0"><Action quiet label={tr('放弃更改','Discard')} disabled={!p.dirty||p.busy} onPress={p.onDiscard}/><Action primary label={p.busy?tr('正在保存…','Saving…'):tr('保存并应用','Save and apply')} disabled={!p.dirty||p.busy} onPress={p.onSave}/></View>
    </View>
  </View>;
  if(p.floating)return <View class={`px-4 rounded-2xl border border-border ${compact()?"py-[10px]":"py-3"}`} style={{boxShadow:elevation("popover"),...material("floating")}}>{body()}</View>;
  return <View class="pt-[10px] border-t border-grid">{body()}</View>;
}

const dnsDefault = {enable:true,enhancedMode:'fake-ip',ipv6:false,nameserver:['1.1.1.1','223.5.5.5'],defaultNameserver:['1.1.1.1','223.5.5.5'],fallback:[],fakeIPFilter:[]};
const sniffDefault = {enable:true,overrideDestination:false,forceDNSMapping:true,parsePureIP:true,httpPorts:['80','8080-8880'],tlsPorts:['443','8443'],quicPorts:['443'],skipDomain:[],forceDomain:[],skipSrcAddress:[],skipDstAddress:[]};
/** Each scope owns its draft. Failed validation leaves every field intact. */
export function FeatureEditor(p:{page:PageProps;kind:'dns'|'sniffer';scopeId?:()=>string;onSourceChange?:(value:string)=>void;floatingBar?:boolean}) {
  const source=signal('config'),draft=signal<any>({}),base=signal(''),error=signal(''),notice=signal(''),saving=signal(false),loaded=signal(false);
  const lists=signal<Record<string,string>>({}); let key='\u0000'; let generation=0; let alive=true;
  const drafts=featureDrafts;
  effect(()=>p.onSourceChange?.(source()));
  const capture=()=>({source:source(),draft:clone(draft()),lists:{...lists()}});
  const restore=(s:any)=>{source.set(s.source);draft.set(clone(s.draft));lists.set({...s.lists});};
  const cacheKey=(id:string)=>p.kind+':'+id;
  const retain=()=>{if(key!=='\u0000'&&loaded())drafts.set(cacheKey(key),{value:capture(),base:base()});};
  cleanup(()=>{retain();alive=false;generation++;});
  async function load(id:string) {
    const seq=++generation;loaded.set(false);error.set('');notice.set('');
    try {
      const s=await p.page.call<any>('desktop.snapshot',{page:'settings',scopeId:id});if(seq!==generation)return;
      const own=id?s.scope?.[p.kind]:s.network?.[p.kind];
      const value=clone(own??s.features?.[p.kind]??(p.kind==='dns'?dnsDefault:sniffDefault));
      const stringLists:Record<string,string>={};Object.entries(value).forEach(([k,v])=>{if(Array.isArray(v))stringLists[k]=v.join('\n');});
      if(s.features?.error)error.set(s.features.error);const fresh={source:own?'custom':'config',draft:value,lists:stringLists};const cached=drafts.get(cacheKey(id));base.set(cached?.base??JSON.stringify(fresh));restore(cached?.value??fresh);loaded.set(true);
    }catch(e){if(seq===generation)error.set(errorText(e));}
  }
  effect(()=>{const id=p.scopeId?.()??'';if(key===id)return;retain();key=id;void load(id);});
  const dirty=()=>JSON.stringify(capture())!==base();
  watchDesktopDraft(()=>key==='\u0000'?'':`feature:${p.kind}:${key}`,()=>saving()||(loaded()?dirty():!!drafts.get(cacheKey(key))&&JSON.stringify(drafts.get(cacheKey(key))!.value)!==drafts.get(cacheKey(key))!.base));
  const set=(k:string,v:any)=>draft.set({...draft(),[k]:v});
  const setList=(k:string,v:string)=>lists.set({...lists(),[k]:v});
  async function save(){saving.set(true);error.set('');notice.set('');try{const value={...draft()};Object.entries(lists()).forEach(([k,v])=>value[k]=splitLines(v));const saved=capture();const savedKey=cacheKey(key);await p.page.call('desktop.features.save',{id:key,[p.kind]:source()==='config'?null:value});if(!alive||savedKey!==cacheKey(key)){const retained=drafts.get(savedKey)?.value??saved;const committed=JSON.stringify(saved);drafts.set(savedKey,{value:retained,base:committed});setDesktopDraft('feature:'+savedKey,JSON.stringify(retained)!==committed);await p.page.refresh();return;}base.set(JSON.stringify(saved));drafts.delete(cacheKey(key));notice.set(tr('设置已应用','Settings applied'));await p.page.refresh();}catch(e){if(alive)error.set(errorText(e));}finally{if(alive)saving.set(false);}}
  const listField=(key:string,label:string,height=64)=><View class="px-4 py-3 gap-[7px] bg-surface"><Label text={label} weight={500} size={12.5}/><Field testID={p.kind+'-'+key} accessibilityLabel={label} multiline height={height} value={lists()[key]??''} onChange={v=>setList(key,v)} placeholder={tr('每行一项','One entry per line')}/></View>;
  const boolRow=(label:string,key:string)=><SettingRow title={label}><Toggle showLabel={false} label={label} checked={!!draft()[key]} onChange={v=>set(key,v)}/></SettingRow>;
  return <View class="flex-1 min-w-0">
    <Scroll class="flex-1 min-h-0" contentClass="pt-[2px] pb-3 gap-2">
      <If when={!loaded()&&!error()}><Label text={tr('正在读取配置…','Reading configuration…')} muted/></If>
      <If when={loaded()}>
        <Group><SettingRow title={tr('设置来源','Configuration source')} description={p.kind==='dns'?tr('TUN 使用内置 DNS；自定义设置会清除单独的 DNS 启用覆盖。','TUN uses the built-in DNS. Saving custom settings clears the separate DNS enable override.'):tr('自定义设置会清除单独的嗅探启用覆盖。','Saving custom settings clears the separate sniffer enable override.')}>
          <BaseSelect testID={p.kind+'-source'} label={tr('设置来源','Configuration source')} items={[{value:'config',title:tr('跟随订阅与 YAML','Follow profile and YAML')},{value:'custom',title:tr('自定义','Custom')}]} value={source()} onChange={v=>source.set(v)}/>
        </SettingRow></Group>
        <If when={source()==='custom'}>
          <Section title={p.kind==='dns'?tr('内置 DNS','Built-in DNS'):tr('域名嗅探','Domain sniffing')}/>
          <Group>
            {boolRow(p.kind==='dns'?tr('启用 DNS','Enable DNS'):tr('启用域名嗅探','Enable domain sniffing'),'enable')}
            <If when={p.kind==='dns'}><SettingRow title={tr('工作模式','Enhanced mode')}><BaseSelect label={tr('工作模式','Enhanced mode')} items={choices(['fake-ip','redir-host'])} value={draft().enhancedMode??'fake-ip'} onChange={v=>set('enhancedMode',v)}/></SettingRow>{boolRow(tr('解析 IPv6','Resolve IPv6'),'ipv6')}</If>
            <If when={p.kind==='sniffer'}>{boolRow(tr('覆盖目标地址','Override destination'),'overrideDestination')}{boolRow(tr('强制 DNS 映射','Force DNS mapping'),'forceDNSMapping')}{boolRow(tr('解析纯 IP 流量','Parse pure IP traffic'),'parsePureIP')}</If>
          </Group>
          <If when={p.kind==='dns'}><Group>
            {listField('nameserver',tr('DNS 服务器','Nameservers'))}
            {listField('defaultNameserver',tr('引导 DNS','Bootstrap nameservers'))}
            {listField('fallback',tr('备用 DNS','Fallback nameservers'))}
            {listField('fakeIPFilter',tr('Fake IP 排除域名','Fake IP exclusions'))}
          </Group></If>
          <If when={p.kind==='sniffer'}><Group>
            {listField('httpPorts','HTTP '+tr('端口','ports'))}
            {listField('tlsPorts','TLS '+tr('端口','ports'))}
            {listField('quicPorts','QUIC '+tr('端口','ports'))}
            {listField('skipDomain',tr('跳过域名','Skip domains'))}
            {listField('forceDomain',tr('强制嗅探域名','Force domains'))}
            {listField('skipSrcAddress',tr('跳过来源地址','Skip source addresses'))}
            {listField('skipDstAddress',tr('跳过目标地址','Skip destination addresses'))}
          </Group></If>
        </If>
      </If>
      <If when={!loaded()&&!!error()}><Feedback text={error()} danger/><Row><Action label={tr('重试','Retry')} onPress={()=>void load(key)}/></Row></If>
    </Scroll>
    <If when={loaded()}><SaveBar floating={!!p.floatingBar} dirty={dirty()} busy={saving()} error={error()} notice={notice()} onSave={()=>void save()} onDiscard={()=>{restore(JSON.parse(base()));error.set('');notice.set('');drafts.delete(cacheKey(key));}}/></If>
  </View>;
}
  const tab=signal('general'),err=signal(''),notice=signal(''),saving=signal(false),initialized=signal(false);
  const net=signal<any>({}),netBase=signal(''),test=signal<any>({}),testBase=signal('');
  const shortcuts=signal<string[]>([]),shortcutBase=signal(''),shortcutOpen=signal(false),runtime=signal(''),runtimeOpen=signal(false),runtimeReadOnly=signal(true),runtimeBase=signal(''),closing=signal('');
  const restore=signal<any>(null),restorePath=signal(''),diagURL=signal('https://www.gstatic.com/generate_204');
  const remote=signal<any>({}),remoteBase=signal(''),remoteOpen=signal(false),remoteReset=signal(false),remoteMeshConfirm=signal(false);

export function SettingsPage(p:PageProps) {
  watchDesktopDraft('settings',()=>saving()||initialized()&&(JSON.stringify(net())!==netBase()||JSON.stringify(test())!==testBase())||shortcutOpen()&&JSON.stringify(shortcuts())!==shortcutBase()||remoteOpen()&&JSON.stringify(remote())!==remoteBase()||runtimeOpen()&&!runtimeReadOnly()&&runtime()!==runtimeBase());
  effect(()=>{const s=p.snapshot();if(!s.prefs || !('shortcuts' in s.prefs) || initialized())return;net.set(clone(s.network??{}));netBase.set(JSON.stringify(net()));const pref=s.prefs;test.set({testURL:pref.testURL,testTimeoutMS:pref.testTimeoutMS,testConcurrency:pref.testConcurrency});testBase.set(JSON.stringify(test()));shortcuts.set([...(Array.isArray(pref.shortcuts)?pref.shortcuts:['','','','','',''])]);shortcutBase.set(JSON.stringify(shortcuts()));initialized.set(true);});
  const pref=()=>p.snapshot().prefs??{};
  const closeEditor=(kind:string)=>{const dirty=kind==='shortcuts'?JSON.stringify(shortcuts())!==shortcutBase():kind==='remote'?JSON.stringify(remote())!==remoteBase():runtime()!==runtimeBase();if(dirty){closing.set(kind);return;}if(kind==='shortcuts')shortcutOpen.set(false);else if(kind==='remote')remoteOpen.set(false);else runtimeOpen.set(false);};
  async function work(fn:()=>Promise<void>){if(saving())return;saving.set(true);err.set('');notice.set('');try{await fn();await p.refresh();}catch(e){err.set(errorText(e));}finally{saving.set(false);}}
  const savePref=(key:string,value:any)=>void work(async()=>{await p.call('desktop.prefs.save',{[key]:value});});
  const changeNet=(key:string,value:any)=>net.set({...net(),[key]:value});
  const changeTest=(key:string,value:any)=>test.set({...test(),[key]:value});
  async function exportBackup(){const r=await nativeCall<any>('desktop.file.save',{kind:'backup',name:'Gopurr-backup.zip'});if(r.path){await p.call('desktop.backup.export',{path:r.path});notice.set(tr('备份已导出','Backup exported'));}}
  async function inspectBackup(){const r=await nativeCall<any>('desktop.file.open',{kind:'backup'});if(r.path){const result=await p.call('desktop.backup.inspect',{path:r.path});restorePath.set(r.path);restore.set(result);}}
  function openShortcuts(){shortcuts.set([...(Array.isArray(pref().shortcuts)?pref().shortcuts:['','','','','',''])]);shortcutBase.set(JSON.stringify(shortcuts()));shortcutOpen.set(true);err.set('');}
  const compact=()=>windowSize().width<960||windowSize().height<660;
  let runtimeSeq=0;
  cleanup(()=>{runtimeSeq++;});
  async function showRuntime(){const seq=++runtimeSeq;const r=await p.call<any>('desktop.runtime.config');if(seq!==runtimeSeq)return;runtime.set(r.yaml??'');runtimeBase.set(runtime());runtimeReadOnly.set(r.readOnly!==false);runtimeOpen.set(true);}
  const boolRow=(title:string,description:string,key:string)=><SettingRow title={title} description={description}><Toggle checked={!!pref()[key]} onChange={v=>savePref(key,v)} disabled={saving()}/></SettingRow>;
  const selectRow=(title:string,description:string,key:string,items:{value:string;title:string}[])=><SettingRow title={title} description={description}><Select items={items} value={String(pref()[key]??({language:'system',appearance:'system',dockVisibility:'show',systemProxyStartup:'last',lightDelaySeconds:60,autoUpdateHours:0} as any)[key]??'')} onChange={v=>savePref(key,['lightDelaySeconds','autoUpdateHours','autoFallbackCheckSeconds'].includes(key)?Number(v):v)} disabled={saving()}/></SettingRow>;
  const update=()=>p.snapshot().update??{};const diagnostics=()=>p.snapshot().diagnostics??{};
  return <View testID="desktop-settings" class="flex-1 min-w-0">
    <View class={`${compact()?"px-4 pt-[10px] pb-2":"px-6 pt-5 pb-[10px]"} gap-[10px]`}>
      <Heading title={tr('设置','Settings')} description={tr('偏好自动保存；网络与测试设置确认后应用','Preferences save automatically; review network and test changes before applying')}/>
      <Tabs fit value={tab()} onChange={v=>{tab.set(v);err.set('');notice.set('');}} items={[{id:'general',label:tr('常规','General')},{id:'network',label:tr('网络','Network')},{id:'latency',label:tr('延迟测试','Latency')},{id:'maintenance',label:tr('维护','Maintenance')},{id:'dns',label:'DNS'},{id:'sniffer',label:tr('域名嗅探','Sniffer')},{id:'diagnostics',label:tr('诊断','Diagnostics')}]}/>
    </View>
    <If when={tab()!=='dns'&&tab()!=='sniffer'}>
      <Scroll testID="settings-scroll" class="flex-1 min-h-0" contentClass={`${compact()?"px-4 pt-[2px] pb-2":"px-6 pt-1 pb-4"} gap-2`}>
    <If when={!!err()&&!shortcutOpen()&&!restore()&&!remoteOpen()&&tab()!=='network'&&tab()!=='latency'}><Feedback text={err()} danger/></If><If when={!!notice()&&tab()!=='network'&&tab()!=='latency'}><Feedback text={notice()}/></If>
    <If when={tab()==='general'}><Section title={tr('外观','Appearance')}/><Group>
      {selectRow(tr('语言','Language'),tr('立即生效；不支持的系统语言使用英文','Applied immediately; unsupported system languages use English'),'language',[{value:'system',title:tr('跟随系统','System')},{value:'zh-Hans',title:'简体中文'},{value:'en',title:'English'}])}
      {selectRow(tr('主题','Theme'),tr('窗口与内容统一配色，切换后立即生效','Applies to window and content immediately'),'appearance',[{value:'system',title:tr('跟随系统','System')},{value:'light',title:tr('浅色','Light')},{value:'dark',title:tr('深色','Dark')}])}
      <If when={desktopPlatform()==='darwin'&&supportsDockVisibility()}>{selectRow(tr('显示程序坞图标','Dock icon'),tr('关闭后仍显示，点击图标重新打开窗口','Click the icon to reopen the window'),'dockVisibility',[{value:'hide',title:tr('隐藏','Hidden')},{value:'follow-window',title:tr('跟随窗口','With window')},{value:'show',title:tr('显示','Shown')}])}</If>
    </Group><Section title={tr('启动与行为','Startup and behavior')}/><Group>
      {boolRow(tr('登录时启动 Gopurr','Launch at login'),tr('登录电脑后自动运行，无需手动打开','Start automatically when you log in'),'autoLaunch')}
      {boolRow(tr('静默启动','Start silently'),tr('启动后仅驻留菜单栏或托盘，可随时打开窗口','Keep the app in the menu bar or tray on startup'),'silentStart')}
      {selectRow(tr('启动时系统代理','System proxy on startup'),tr('仅影响下次启动，做出开关不改变当前状态','Applies on the next launch'),'systemProxyStartup',[{value:'last',title:tr('恢复上次状态','Restore previous')},{value:'on',title:tr('开启','On')},{value:'off',title:tr('关闭','Off')}])}
      {boolRow(tr('切换节点时关闭旧连接','Close old connections on switch'),tr('让已有连接尽快使用新节点','Move existing connections to the selected proxy'),'closeOnSwitch')}
      <SettingRow title={tr('节点不可达时自动回退','Fall back to the previous node when unreachable')} description={tr('定期检测当前手动节点，连接不上时回退到上一个可用节点','Periodically check the selected node and revert to the previous working node')}><Toggle testID="settings-auto-fallback" checked={!!pref().autoFallback} onChange={v=>savePref('autoFallback',v)} disabled={saving()}/></SettingRow>
      {selectRow(tr('自动回退检测间隔','Fallback check interval'),tr('检测当前节点是否可用','How often the current node is checked'),'autoFallbackCheckSeconds',choices(['15','30','60','120']))}
      <If when={p.snapshot().autoFallback?.events?.length}>{(()=>{const e=p.snapshot().autoFallback.events[p.snapshot().autoFallback.events.length-1];return <Label text={`${tr('最近回退','Last fallback')}: ${e.group} ${e.from} → ${e.to}`} muted size={11.5}/>;})()}</If>
      <If when={desktopPlatform()!=='linux'}><SettingRow title={tr('全局快捷键','Global shortcuts')} description={tr('显示窗口、系统代理、TUN 和模式切换','Window, system proxy, TUN and routing modes')}><Action label={tr('编辑快捷键','Edit shortcuts')} onPress={openShortcuts}/></SettingRow></If>
    </Group><Section title={tr('运行与更新','Runtime and updates')}/><Group>{boolRow(tr('轻量模式','Lightweight mode'),tr('窗口关闭后释放界面资源，后端、托盘与代理继续运行','Release interface resources after closing; the backend, tray and proxy keep running'),'lightMode')}<SettingRow title={tr('进入轻量模式前等待','Delay before lightweight mode')}><Select items={[{value:'30',title:tr('30 秒','30s')},{value:'60',title:tr('60 秒','60s')},{value:'300',title:tr('5 分钟','5m')}]} value={String(pref().lightDelaySeconds??60)} onChange={v=>savePref('lightDelaySeconds',Number(v))} disabled={saving()||!pref().lightMode}/></SettingRow>{selectRow(tr('自动更新订阅','Update profiles automatically'),tr('按订阅更新时间间隔检查','Check profiles at the selected interval'),'autoUpdateHours',[{value:'0',title:tr('关闭','Off')},...['6','12','24'].map(value=>({value,title:value+' '+tr('小时','hours')}))])}</Group></If>
    <If when={tab()==='network'}><Group><SettingRow title={tr('远程 Web 控制台','Remote web console')} description={tr('管理监听地址、访问令牌与局域网入口','Manage listening address, access token and LAN entry')}><Action label={tr('配置','Configure')} onPress={()=>void work(async()=>{const config=await p.call<any>('desktop.remote.get');remote.set(clone(config));remoteBase.set(JSON.stringify(remote()));remoteOpen.set(true);})}/></SettingRow><SettingRow title={tr('AI 工具接口（MCP）','AI tools (MCP)')} description={tr('允许本机 AI 助手通过 MCP 查看状态、切换节点与开关网络；以 Gopurr --mcp 启动','Let local AI assistants check status, switch proxies and toggle networking via MCP; launch with Gopurr --mcp')}><Toggle testID="settings-mcp" checked={!!pref().mcpEnabled} onChange={v=>savePref('mcpEnabled',v)} disabled={saving()}/></SettingRow><If when={p.snapshot().mcp?.error}><Label text={p.snapshot().mcp.error} size={12} color={colors().danger}/></If><SettingRow title={tr('混合代理端口','Mixed proxy port')} description={tr('本机应用与局域网设备使用此端口','Apps and LAN devices connect through this port')}><View class="w-[92px]"><Field value={String(net().mixedPort??7890)} onChange={v=>changeNet('mixedPort',v)}/></View></SettingRow><SettingRow title={tr('允许局域网连接','Allow LAN connections')} description={tr('局域网设备可经由本机代理上网','LAN devices can use this machine as a proxy')}><Toggle testID="settings-allow-lan" checked={!!net().allowLan} onChange={v=>changeNet('allowLan',v)}/></SettingRow><SettingRow title="IPv6" description={tr('为代理与 DNS 启用 IPv6','Enable IPv6 for proxy and DNS')}><Toggle checked={!!net().ipv6} onChange={v=>changeNet('ipv6',v)}/></SettingRow><SettingRow title={tr('统一延迟测试','Unified latency')} description={tr('测速使用同一组请求参数','Latency tests share the same request options')}><Toggle checked={!!net().unified} onChange={v=>changeNet('unified',v)}/></SettingRow><SettingRow title="TUN Stack" description={tr('建议 mips；官方默认栈','Suggested: mips; the upstream default')}><Select items={choices(['mixed','system','gvisor','mips'])} value={net().tunStack??(desktopPlatform()==='darwin'?'gvisor':'mixed')} onChange={v=>changeNet('tunStack',v)}/></SettingRow><SettingRow title={tr('TUN 自动路由','TUN automatic routing')} description={tr('自动绕过局域网与保留地址','Bypass LAN and reserved addresses automatically')}><Toggle checked={!!net().tunAutoRoute} onChange={v=>changeNet('tunAutoRoute',v)}/></SettingRow></Group></If>
    <If when={tab()==='latency'}><Group><SettingRow title={tr('测试地址','Test URL')} description={tr('节点测速请求的目标地址','Target used by proxy latency tests')}><View class="w-[230px]"><Field value={test().testURL??''} onChange={v=>changeTest('testURL',v)}/></View></SettingRow><SettingRow title={tr('超时（毫秒）','Timeout (ms)')} description={tr('超过该时间视为不可用','Longer responses count as unavailable')}><Select items={choices(['3000','6000','10000','15000','30000'])} value={String(test().testTimeoutMS??6000)} onChange={v=>changeTest('testTimeoutMS',Number(v))}/></SettingRow><SettingRow title={tr('并发数','Concurrency')} description={tr('同时测试的节点数量','Number of proxies tested at once')}><Select items={choices(['1','4','8','16','32'])} value={String(test().testConcurrency??8)} onChange={v=>changeTest('testConcurrency',Number(v))}/></SettingRow></Group><Label text={tr('用于下次节点延迟测试；测试请求由当前内核执行。','Used for the next latency test; requests run through the current core.')} muted size={11.5}/></If>
    <If when={tab()==='maintenance'}><View class="flex-row items-center justify-between px-[18px] pb-[2px]"><Label text={tr('当前版本','Current version')} muted size={12}/><Label text={p.snapshot().status?.version??'—'} size={12.5} weight={600} tabular/></View><Group><SettingRow title={tr('本地备份','Local backup')} description={tr('包含订阅、覆写与偏好；可能包含访问凭据','Includes profiles, overrides and preferences; may contain credentials')}><Action label={tr('导出备份','Export backup')} onPress={()=>void work(exportBackup)} disabled={saving()}/><Action label={tr('恢复备份…','Restore backup…')} onPress={()=>void work(inspectBackup)} disabled={saving()}/></SettingRow></Group><Section title={tr('软件更新','Software update')}/><Group><SettingRow title={tr('自动检查软件更新','Check for updates automatically')} description={tr('每天检查一次，新版本仍需确认安装','Check daily; installation still requires confirmation')}><Toggle checked={!!pref().checkAppUpdates} onChange={v=>savePref('checkAppUpdates',v)} disabled={saving()}/></SettingRow><SettingRow title={update().version?`${tr('版本','Version')} ${update().version}`:tr('应用更新','App updates')} description={update().error||({checking:tr('正在检查…','Checking…'),current:tr('当前已是最新版本','Up to date'),available:tr('新版本可用','Update available'),downloading:tr('正在下载…','Downloading…'),ready:tr('更新已准备好','Update ready')} as any)[update().phase]||tr('检查已签名的应用更新','Check for signed application updates')}><Action label={tr('检查更新','Check updates')} disabled={saving()||['checking','downloading'].includes(update().phase)||update().enabled===false} onPress={()=>void work(async()=>{await p.call('desktop.update.check');})}/><If when={['available','downloading','ready','failed'].includes(update().phase)}><Action label={tr('详情','Details')} onPress={()=>void work(async()=>{await p.call('desktop.update.show');})}/></If></SettingRow></Group><Section title={tr('内核与数据','Core and data')}/><Group><SettingRow title={tr('运行时配置','Runtime configuration')} description={tr('查看当前内核最终使用的 YAML','View the final YAML used by the running core')}><Action label={tr('查看 YAML','View YAML')} onPress={()=>void work(showRuntime)}/></SettingRow><SettingRow title={tr('数据目录','Data directory')}><Action label={desktopPlatform()==='darwin'?tr('在访达中打开','Reveal in Finder'):desktopPlatform()==='windows'?tr('在资源管理器中显示','Show in Explorer'):tr('在文件管理器中打开','Open in File Manager')} onPress={()=>void work(async()=>{const r=await p.call<any>('desktop.runtime.reveal');await nativeCall('desktop.reveal',{path:r.path});})}/></SettingRow><SettingRow title={tr('重新加载内核','Reload core')} description={tr('重新应用当前配置，现有连接可能中断','Apply the active configuration again; connections may restart')}><Action label={tr('重新加载','Reload')} onPress={()=>void work(async()=>{await p.call('desktop.engine.reload');})} disabled={saving()}/></SettingRow></Group></If>
    <If when={tab()==='diagnostics'}>
      <Panel gap={12}>
        <Field label={tr('测试地址','Test URL')} value={diagURL()} onChange={v=>diagURL.set(v)}/>
        <Row justify="flex-end" wrap gap={8}>
          <Action label={tr('复制诊断报告','Copy diagnostic report')} disabled={!diagnostics().steps?.length||diagnostics().running||saving()} onPress={()=>void work(async()=>{const report=await p.call<any>('desktop.diagnostics.report');await nativeCall('desktop.clipboard.write',{text:report.text});notice.set(tr('已复制脱敏报告','Redacted report copied'));})}/>
          <Action primary label={diagnostics().running?tr('正在诊断…','Diagnosing…'):tr('开始诊断','Run diagnostics')} disabled={diagnostics().running||saving()} onPress={()=>void work(async()=>{await p.call('desktop.diagnostics.start',{url:diagURL()});})}/>
          <If when={diagnostics().running}><Action label={tr('取消','Cancel')} onPress={()=>void work(async()=>{await p.call('desktop.diagnostics.cancel');})}/></If>
        </Row>
        <Label text={tr('分别检查控制接口、端口、系统代理、DNS、直连与代理请求，并通过混合端口检测常用站点。','Check the controller, port, system proxy, DNS, direct and proxied requests, then test common sites through the mixed port.')} muted size={12} lines={2}/>
      </Panel>
      <If when={!!diagnostics().steps?.length}><DiagnosticRows items={diagnostics().steps??[]}/></If>
      <If when={!diagnostics().steps?.length}><Panel><Empty icon="shield" title={tr('准备就绪','Ready to diagnose')} description={tr('将检测 Google、GitHub、YouTube、ChatGPT、X 与 Telegram。诊断不会更改代理、DNS 或路由设置。','Checks Google, GitHub, YouTube, ChatGPT, X and Telegram. Diagnostics do not change proxy, DNS or routing settings.')}/></Panel></If>
      <If when={!!diagnostics().sites?.length}>
        <Section title={tr('常用站点','Common sites')} subtitle={diagSiteSummary(diagnostics().sites??[],diagnostics().running)}/>
        <DiagnosticRows items={diagnostics().sites??[]}/>
        <Label text={tr('通过当前混合端口访问；结果受节点、规则与 DNS 影响，不代表视频速度或账号可用。','Requests go through the current mixed port; results depend on the proxy, rules and DNS and do not measure video speed or account access.')} muted size={11.5} lines={2}/>
      </If>
    </If>
      </Scroll>
    </If>
    <If when={tab()==='network'||tab()==='latency'}>
      <View class={compact()?"px-4 py-2":"px-6 pt-[10px] pb-4"}>
        <If when={tab()==='network'}><SaveBar floating error={err()} notice={notice()} dirty={JSON.stringify(net())!==netBase()} busy={saving()} onDiscard={()=>net.set(JSON.parse(netBase()))} onSave={()=>void work(async()=>{const port=Number(net().mixedPort);if(!Number.isInteger(port)||port<1||port>65535)throw Error(tr('端口须为 1–65535 的整数','Port must be an integer from 1 to 65535'));await p.call('desktop.network.save',{mixedPort:port,allowLan:net().allowLan,ipv6:net().ipv6,unified:net().unified,tunStack:net().tunStack,tunAutoRoute:net().tunAutoRoute});netBase.set(JSON.stringify(net()));notice.set(tr('网络设置已应用','Network settings applied'));})}/></If>
        <If when={tab()==='latency'}><SaveBar floating error={err()} notice={notice()} dirty={JSON.stringify(test())!==testBase()} busy={saving()} onDiscard={()=>test.set(JSON.parse(testBase()))} onSave={()=>void work(async()=>{await p.call('desktop.prefs.save',test());testBase.set(JSON.stringify(test()));notice.set(tr('测试设置已保存','Test settings saved'));})}/></If>
      </View>
    </If>
    <If when={tab()==='dns'||tab()==='sniffer'}>
      <View class={`flex-1 min-w-0 ${compact()?"px-4 pb-[10px]":"px-6 pb-4"}`}>
        <If when={tab()==='dns'}><FeatureEditor page={p} kind="dns" floatingBar/></If>
        <If when={tab()==='sniffer'}><FeatureEditor page={p} kind="sniffer" floatingBar/></If>
      </View>
    </If>
  <Modal title={tr('全局快捷键','Global shortcuts')} open={shortcutOpen()} onClose={()=>closeEditor('shortcuts')} error={err()} footer={()=><Row justify="space-between"><Action label={tr('放弃更改','Discard')} disabled={saving()} onPress={()=>{shortcuts.set(JSON.parse(shortcutBase()));shortcutOpen.set(false);}}/><Action label={tr('保存快捷键','Save shortcuts')} primary disabled={saving()||JSON.stringify(shortcuts())===shortcutBase()} onPress={()=>void work(async()=>{await p.call('desktop.prefs.save',{shortcuts:shortcuts()});shortcutBase.set(JSON.stringify(shortcuts()));shortcutOpen.set(false);})}/></Row>}><Label text={tr(`例如 ${desktopPlatform()==='darwin'?'Cmd+Shift+G':'Ctrl+Shift+G'}。留空以禁用；快捷键不能重复。`,`For example ${desktopPlatform()==='darwin'?'Cmd+Shift+G':'Ctrl+Shift+G'}. Leave empty to disable; bindings must be unique.`)} muted/><Each of={['显示窗口','系统代理','TUN','规则模式','全局模式','直连模式']}>{(label,index)=><Field label={tr(label(),['Show window','System proxy','TUN','Rule mode','Global mode','Direct mode'][index()])} value={shortcuts()[index()]??''} onChange={v=>{const next=[...shortcuts()];next[index()]=v;shortcuts.set(next);}}/>}</Each></Modal>
  <Modal title={tr('恢复本地备份','Restore local backup')} open={!!restore()} onClose={()=>restore.set(null)} error={err()} footer={()=><Row justify="flex-end"><Action label={tr('取消','Cancel')} disabled={saving()} onPress={()=>restore.set(null)}/><Action label={tr('替换并恢复','Replace and restore')} primary disabled={saving()} onPress={()=>void work(async()=>{await p.call('desktop.backup.restore',{path:restorePath()});restore.set(null);await p.refresh();initialized.set(false);notice.set(tr('备份已恢复','Backup restored'));})}/></Row>}><Label text={restorePath()} muted/><Label text={`${tr('创建时间','Created')}: ${restore()?.created??'—'}`}/><Label text={`${restore()?.count??0} ${tr('个订阅','profiles')}`}/><Label text={tr('将替换当前订阅、覆写与偏好；本机启动项、快捷键、代理端口与 TUN 保持本机设置。','Replace profiles, overrides and preferences. This machine keeps its launch, shortcuts, proxy port and TUN settings.')}/><Each of={restore()?.profiles??[]} key={(v:any)=>v.id||v.name}>{(v:any)=><Label text={v().name}/>}</Each></Modal>
  <Modal title={tr('运行时 YAML','Runtime YAML')} open={runtimeOpen()} onClose={()=>closeEditor('runtime')} width={700} height={520} error={err()} footer={()=><Row justify="space-between"><Action label={tr('复制','Copy')} onPress={()=>void nativeCall('desktop.clipboard.write',{text:runtime()}).catch(e=>err.set(errorText(e)))}/><If when={!runtimeReadOnly()}><Action primary label={tr('保存并应用','Save and apply')} disabled={saving()||runtime()===runtimeBase()} onPress={()=>void work(async()=>{await p.call('desktop.runtime.local.save',{yaml:runtime()});runtimeBase.set(runtime());})}/></If></Row>}><Label text={runtimeReadOnly()?tr('订阅原始 YAML，只读查看。','Original profile YAML, read only.'):tr('编辑本地配置；保存前会验证完整 YAML。','Edit the local configuration; the complete YAML is validated before saving.')} muted/><YamlEditor testID="runtime-yaml" accessibilityLabel={tr('运行时 YAML','Runtime YAML')} height={350} value={runtime()} readonly={runtimeReadOnly()} onChange={v=>runtime.set(v)}/></Modal>
  <Modal title={tr('远程 Web 控制台','Remote web console')} open={remoteOpen()} onClose={()=>closeEditor('remote')} error={err()||p.snapshot().remote?.error} footer={()=><Action primary label={tr('保存并应用','Save and apply')} disabled={saving()||JSON.stringify(remote())===remoteBase()} onPress={()=>void work(async()=>{const port=Number(remote().port);if(!Number.isInteger(port)||port<1||port>65535)throw Error(tr('端口须为 1–65535 的整数','Port must be an integer from 1 to 65535'));await p.call('desktop.remote.save',{...remote(),port});remoteBase.set(JSON.stringify(remote()));remoteOpen.set(false);})}/>}><Toggle label={tr('启用远程控制台','Enable remote console')} checked={!!remote().enabled} onChange={v=>remote.set({...remote(),enabled:v})}/><Select label={tr('监听地址','Bind address')} items={[{value:'127.0.0.1',title:tr('仅本机','Localhost only')},{value:'0.0.0.0',title:tr('所有网络接口','All network interfaces')}]} value={remote().bind??'127.0.0.1'} onChange={v=>remote.set({...remote(),bind:v})}/><Field label={tr('端口','Port')} value={String(remote().port??9090)} onChange={v=>remote.set({...remote(),port:v})}/><Field label={tr('访问令牌','Access token')} secret value={remote().token??''} onChange={v=>remote.set({...remote(),token:v})}/><Row wrap><Action label={tr('复制令牌','Copy token')} disabled={!remote().token} onPress={()=>void nativeCall('desktop.clipboard.write',{text:remote().token}).catch(e=>err.set(errorText(e)))}/><Action label={tr('重新生成令牌…','Regenerate token…')} disabled={saving()||p.snapshot().remote?.busy} onPress={()=>remoteReset.set(true)}/><Action label={tr('读取当前令牌','Read current token')} disabled={saving()||p.snapshot().remote?.busy} onPress={()=>void work(async()=>{const r=await p.call<any>('desktop.remote.token');remote.set({...remote(),token:r.token});remoteBase.set(JSON.stringify({...JSON.parse(remoteBase()),token:r.token}));})}/></Row><Each of={p.snapshot().remote?.urls??[]}>{(url:any)=><Row justify="space-between"><View class="flex-1"><Label text={url()} mono muted size={12}/></View><Action label={tr('复制地址','Copy address')} onPress={()=>void nativeCall('desktop.clipboard.write',{text:url()}).catch(e=>err.set(errorText(e)))}/></Row>}</Each><Action label={tr('在组网中开放此端口…','Authorize this port in mesh…')} disabled={saving()||!remote().enabled} onPress={()=>remoteMeshConfirm.set(true)}/><Label text={tr('开放到网络后，任何拥有令牌的设备都可控制代理。请仅向可信设备提供访问。','Devices with this token can control the proxy. Grant access only to trusted devices.')} muted/></Modal>
  <Modal title={tr('重新生成访问令牌？','Regenerate access token?')} open={remoteReset()} onClose={()=>remoteReset.set(false)} error={err()} footer={()=><Row justify="flex-end"><Action label={tr('取消','Cancel')} onPress={()=>remoteReset.set(false)}/><Action danger label={tr('重新生成','Regenerate')} disabled={saving()} onPress={()=>void work(async()=>{await p.call('desktop.remote.regenerateToken');remoteReset.set(false);notice.set(tr('已请求重新生成；完成后点击读取当前令牌。旧令牌将立即失效。','Regeneration requested. Read the current token when finished. The old token will stop working.'));})}/></Row>}><Label text={tr('旧令牌会失效，所有已连接的浏览器都需要重新登录。','The old token will stop working. Connected browsers must sign in again.')}/></Modal>
  <Modal title={tr('允许组网设备访问 Web 控制台？','Allow mesh access to the web console?')} open={remoteMeshConfirm()} onClose={()=>remoteMeshConfirm.set(false)} error={err()} footer={()=><Row justify="flex-end"><Action label={tr('取消','Cancel')} onPress={()=>remoteMeshConfirm.set(false)}/><Action primary label={tr('允许访问此端口','Authorize this port')} disabled={saving()} onPress={()=>void work(async()=>{const snap=await p.call<any>('desktop.snapshot',{page:'mesh'});if(!snap.mesh?.status?.running)throw Error(tr('请先连接组网','Connect to the mesh first'));const existing=snap.mesh.status.services??[];const service=[...new Set([...existing.map((v:any)=>`${v.port}/${v.protocol}`),`${Number(remote().port)}/tcp`])].join(',');await p.call('desktop.mesh.services',{protocol:service,enabled:true});remoteMeshConfirm.set(false);})}/></Row>}><Label text={tr('将把此 Web 端口加入本机访问，并同时允许当前已授权的其他端口。请先保存远程控制台设置，仅向可信设备授权。','Authorize this web port and enable the existing authorized ports. Save the console settings first and grant access only to trusted devices.')}/></Modal>
  <Modal title={tr('放弃未保存的更改？','Discard unsaved changes?')} open={!!closing()} onClose={()=>closing.set('')} footer={()=><Row justify="flex-end"><Action label={tr('继续编辑','Keep editing')} onPress={()=>closing.set('')}/><Action danger label={tr('放弃并关闭','Discard and close')} onPress={()=>{if(closing()==='shortcuts'){shortcuts.set(JSON.parse(shortcutBase()));shortcutOpen.set(false);}else if(closing()==='remote'){remote.set(JSON.parse(remoteBase()));remoteOpen.set(false);}else{runtime.set(runtimeBase());runtimeOpen.set(false);}closing.set('');}}/></Row>}><Label text={tr('关闭会放弃此编辑器的未保存内容。','Closing discards the unsaved content in this editor.')}/></Modal>
  </View>;
}
export default SettingsPage;
