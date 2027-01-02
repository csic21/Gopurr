import { CheckboxControl } from "./ui";
import { colorScheme, effect, Image, List, Scroll, signal, Text, View, windowSize } from 'nsh';
import type { PageProps } from './types';
import { Action, Empty, Feedback, Field, Group, GroupRow, Heading, Icon, Label, Modal, Row, SearchField, StatusDot, Tabs, Toggle, elevation, fmtTime, tint } from './ui';
import { Select } from './select';
import { TooltipBubble } from './tooltip';
import { colors } from '../theme';
import { watchDesktopDraft } from './drafts';
import { nativeCall } from './client';
import { tr } from '../i18n';
import {
  clipboardDirectionItems,
  deviceIP,
  directionFlags,
  filterMeshDevices,
  formatClipBytes,
  peerClipStatusLabel,
  peerDirection,
  serviceProtocol,
} from "../shared/mesh";
import checkMark from '../../assets/icons/check.svg';

const errorText=(e:unknown)=>e instanceof Error?e.message:String(e);
const peerClipStatus=peerClipStatusLabel;
export function filterDevices(devices:any[],query:string){return filterMeshDevices(devices,query);}
export { serviceProtocol };

const tab=signal('devices'),query=signal(''),error=signal(''),notice=signal(''),working=signal(false),guide=signal(false),prepare=signal(false),detail=signal<any>(null),portsOpen=signal(false),portDraft=signal(''),allowAfterSave=signal(false),clear=signal(false),quick=signal<any>(null),quickKind=signal('ssh'),quickPort=signal('22'),quickUser=signal(''),remember=signal(true),probe=signal<any>(null),quickError=signal(''),loginPending=signal(false);

const quickNotice=signal('');

// Shared motion: colour only, matching the rest of the desktop shell.
const MOTION_CLASS="transition-[background-color,border-color,color,opacity] duration-[140ms] ease-out";
const compact=()=>windowSize().width<960||windowSize().height<660;
const pagePadClass=()=>compact()?"px-4":"px-6";
const pageBottomClass=()=>compact()?"pb-3":"pb-5";
const ipWidthClass=()=>compact()?"w-[112px]":"w-[128px]";
const actionsWidthClass=()=>compact()?"w-[192px]":"w-[200px]";
const labelWidthClass=()=>compact()?"w-[148px]":"w-[156px]";

function Chip(p:{name:string;active?:boolean;tone?:"success"|"accent"}) {
  const dark=()=>colorScheme()==="dark";
  const color=()=>p.tone==="success"?colors().success:colors().accent;
  return <View class={`w-7 h-7 shrink-0 rounded-[9px] items-center justify-center ${MOTION_CLASS} ${p.active?"":(dark()?"border border-border":"bg-hover border border-border")}`} style={p.active?{backgroundColor:tint(color(),dark()?"16":"12")}:dark()?{backgroundColor:tint(colors().text,"08")}:undefined}><Icon name={p.name} size={14} color={p.active?color():colors().muted}/></View>;
}

/** A grouped setting line: title and explanation on the left, controls on the right. */
function InfoRow(p:{title:string;description?:string;icon?:string;active?:boolean;tone?:"success"|"accent";children?:any}) {
  return <GroupRow gap={14}>
    <If when={!!p.icon}><Chip name={p.icon??"circle"} active={p.active} tone={p.tone}/></If>
    <View class="flex-1 min-w-0 gap-[2px]">
      <Label text={p.title} weight={500} size={13} lines={2} tooltip={p.title}/>
      <If when={!!p.description}><Label text={p.description??''} muted size={11.5} lines={2} tooltip={p.description}/></If>
    </View>
    <View class="flex-row items-center gap-2 shrink-0">{p.children}</View>
  </GroupRow>;
}

function FieldLabel(p:{title:string;description?:string}) {
  return <View class="flex-1 min-w-0 gap-[2px]"><Label text={p.title} weight={500} size={13} lines={2} tooltip={p.title}/><If when={!!p.description}><Label text={p.description??''} muted size={11.5} lines={2} tooltip={p.description}/></If></View>;
}

export function MeshPage(p:PageProps){
  watchDesktopDraft('mesh',()=>portsOpen()||!!quick()||working());
  const m=()=>p.snapshot().mesh??{};const s=()=>m().status??{};
  const clip=()=>p.snapshot().clipboard??{enabled:false,autoSend:true,supportsWatch:true,meshRunning:!!s().running,peers:[]};
  const clipPeers=()=>clip().peers??[];
  const busy=()=>working()||!!m().busy;
  const devices=()=>[...(s().self?.id?[s().self]:[]),...(s().peers??[])];
  const filtered=()=>filterDevices(devices(),query());
  const allowed=()=>s().shieldsKnown&&!s().shieldsUp;
  const services=()=>s().services??[];const blocked=()=>s().blocked??[];
  async function work(fn:()=>Promise<void>,quickContext=false){if(working())return;working.set(true);if(quickContext){quickError.set('');quickNotice.set('');}else error.set('');notice.set('');try{await fn();await p.refresh();}catch(e){(quickContext?quickError:error).set(errorText(e));}finally{working.set(false);}}
  const action=(action:string)=>{
    if(action==='disconnect'){
      loginPending.set(false);
      error.set('');notice.set('');
      void p.call('desktop.mesh.action',{action:'disconnect'}).then(()=>p.refresh()).catch(e=>error.set(errorText(e)));
      return;
    }
    void work(async()=>{await p.call('desktop.mesh.action',{action});});
  };
  async function beginConnect(){loginPending.set(true);try{await p.call('desktop.mesh.action',{action:'connect'});}catch(e){loginPending.set(false);throw e;}}
  effect(()=>{if(loginPending()&&s().authURL&&m().managed&&s().shieldsKnown&&s().shieldsUp&&!m().busy&&!working()){loginPending.set(false);void work(login);}});
  async function login(){const r=await p.call<any>('desktop.mesh.action',{action:'login'});if(r.url)await nativeCall('desktop.openURL',{url:r.url});}
  const openURL=(url:string)=>void work(async()=>{await nativeCall('desktop.openURL',{url});});
  const copy=(text:string)=>void work(async()=>{await nativeCall('desktop.clipboard.write',{text});notice.set(tr('已复制','Copied'));});
  function openPorts(enable:boolean){portDraft.set(serviceProtocol(services()));allowAfterSave.set(enable);portsOpen.set(true);error.set('');}
  function openQuick(d:any){const saved=p.snapshot().meshShortcuts?.[d.id];const kind=saved?.kind??(d.os?.toLowerCase().includes('windows')?'rdp':/mac|darwin/i.test(d.os??'')?'vnc':'ssh');quick.set(d);quickKind.set(kind);quickPort.set(String(saved?.port??({ssh:22,rdp:3389,vnc:5900} as any)[kind]));quickUser.set(saved?.user??'');remember.set(true);probe.set(null);quickError.set('');quickNotice.set('');}
  const quickParams=()=>({id:quick()?.id,kind:quickKind(),port:Number(quickPort()),user:quickUser().trim(),remember:remember()});
  async function connectQuick(){const r=await p.call<any>('desktop.mesh.shortcut',quickParams());if(r.url)await nativeCall('desktop.openURL',{url:r.url});quickNotice.set(tr('已请求打开客户端，请在客户端完成登录','Client requested. Complete authentication in the client.'));}
  const accessReady=()=>!!p.snapshot().meshAccess?.ready;

  // Connection state, kept above the list so the page always says where it stands.
  const statusText=()=>s().running?tr('已连接 Tailscale','Connected to Tailscale'):m().busy?tr('正在连接…','Connecting…'):tr('尚未连接组网','Mesh disconnected');
  const statusColor=()=>s().running?colors().success:m().busy?colors().accent:colors().muted;
  const railColor=()=>s().running?colors().success:m().busy?colors().accent:colors().border;
  const identity=()=>s().running?(s().self?.name??''):'';
  const identityMeta=()=>[deviceIP(s().self),s().tailnet].filter(Boolean).join(' · ')||tr('内置组网内核，使用官方账号授权','Built-in mesh engine with official account authorization');
  const inboundDescription=()=>!s().shieldsKnown?tr('防护状态待确认，请刷新或断开组网','Protection state is unknown; refresh or disconnect'):allowed()?(serviceProtocol(services())?tr('已开放 · 仅限授权端口','Open · authorized ports only')+': '+serviceProtocol(services()):tr('已开放 · 仅限授权端口','Open · authorized ports only')):tr('入站访问已关闭；仍可主动访问其他设备','Inbound access is closed; outbound access remains available');

  const deviceEmpty=()=>{
    if(!s().running)return <Empty icon="mesh" title={tr('连接后显示设备','Devices appear once connected')} description={tr('连接组网后，同一网络中的设备会显示在这里。','Devices in the same tailnet appear here once the mesh is connected.')} action={()=><Action label={tr('连接设置','Connection setup')} onPress={()=>guide.set(true)}/>}/>;
    if(!devices().length)return <Empty icon="mesh" title={tr('没有可显示的设备','No devices to display')} description={tr('同一网络中有权限查看的设备会显示在这里。','Devices you can access in the same tailnet appear here.')} action={()=><Action label={tr('连接设置','Connection setup')} onPress={()=>guide.set(true)}/>}/>;
    return <Empty icon="search" title={tr('没有匹配的设备','No matching devices')} description={tr('没有设备匹配当前搜索。','No devices match the current search.')} action={()=><Action label={tr('清空搜索','Clear search')} onPress={()=>query.set('')}/>}/>;
  };

  return <View class="flex-1">
    <View class={`${pagePadClass()} ${compact()?"pt-[10px] pb-2 gap-[10px]":"pt-5 pb-3 gap-4"}`}>
      <Heading title={tr('组网','Mesh')} description={tr('通过 Tailscale 连接自己的电脑、手机和服务器','Connect your computers, phones and servers through Tailscale')} action={()=><Row gap={6}><Action label={tr('邀请成员','Invite members')} onPress={()=>openURL('https://console.tailscale.com/admin/users')}/><Action label={tr('连接设置','Connection setup')} onPress={()=>guide.set(true)}/><Action label={tr('刷新组网','Refresh')} disabled={busy()} onPress={()=>action('refresh')}/></Row>}/>

      {/* Connection card: identity, one primary action, and the inbound access switch. */}
      <View class="rounded-2xl bg-surface border border-border overflow-hidden" style={{backgroundImage:s().running||m().busy?"radial-gradient(ellipse farthest-side at 0% 0%, "+tint(railColor(),colorScheme()==="dark"?"14":"0f")+", transparent 70%)":undefined,boxShadow:elevation("surface")}}>
        <View class={`flex-row items-center px-4 gap-[14px] ${compact()?"py-[11px]":"py-[14px]"}`}>
          <View class="flex-1 min-w-0 gap-[5px]">
            <View class={`self-start max-w-full shrink min-w-0 flex-row items-center gap-[6px] h-6 px-[9px] rounded-full border ${s().running||m().busy?"":"bg-hover border-border"}`} style={s().running?{backgroundColor:tint(colors().success,colorScheme()==="dark"?"16":"12"),borderColor:tint(colors().success,colorScheme()==="dark"?"26":"20")}:m().busy?{backgroundColor:tint(colors().accent,colorScheme()==="dark"?"16":"12"),borderColor:tint(colors().accent,colorScheme()==="dark"?"26":"20")}:undefined}>
              <StatusDot on={!!s().running} size={6} color={statusColor()} glow={!!s().running}/>
              <Text class={`shrink min-w-0 text-[11.5px] font-semibold tracking-[0.1px] truncate ${s().running?"text-success":m().busy?"text-accent":"text-muted"}`}>{statusText()}</Text>
            </View>
            <View class="flex-row items-baseline gap-2 min-w-0">
              <If when={!!identity()}><Text tooltip={<TooltipBubble text={identity()} />} class={`${compact()?"text-[14px]":"text-[15px]"} font-semibold tracking-[-0.2px] text-text truncate shrink min-w-0`}>{identity()}</Text></If>
              <Text tooltip={<TooltipBubble text={identityMeta()} />} class="text-[11.5px] text-muted truncate shrink min-w-0 tabular-nums">{identityMeta()}</Text>
            </View>
          </View>
          <View class="flex-row items-center gap-[6px] shrink-0">
            <If when={s().running&&!accessReady()}><Action label={tr('准备访问','Prepare access')} disabled={busy()} onPress={()=>prepare.set(true)}/></If>
            <Action label={s().running||s().authURL||m().busy?tr('断开组网','Disconnect'):tr('连接组网','Connect')} primary={!s().running} disabled={!(s().running||s().authURL||m().busy)&&working()} onPress={()=>s().running||s().authURL||m().busy?action('disconnect'):guide.set(true)}/>
          </View>
        </View>
        <View class="h-[1px] bg-grid"/>
        <View class={`flex-row items-center px-4 gap-[14px] ${compact()?"min-h-[46px]":"min-h-[50px]"}`}>
          <Chip name="shield" active={!!allowed()} tone="success"/>
          <View class={`${labelWidthClass()} shrink-0`}><Label text={tr('允许组网设备访问本机','Allow mesh devices to access this machine')} weight={500} size={13} lines={2} tooltip={tr('允许组网设备访问本机','Allow mesh devices to access this machine')}/></View>
          <View class="flex-1 min-w-0"><Label text={inboundDescription()} color={allowed()?colors().muted:colors().faint} size={12} lines={2} tooltip={inboundDescription()}/></View>
          <Toggle checked={!!allowed()} disabled={busy()||!s().shieldsKnown||(!s().running&&!allowed())} label={tr('允许组网设备访问本机','Allow mesh devices to access this machine')} showLabel={false} onChange={v=>v?openPorts(true):action('shieldsUp')}/>
        </View>
      </View>

      <Tabs fit value={tab()} onChange={v=>tab.set(v)} items={[{id:'devices',label:tr('设备','Devices')},{id:'clipboard',label:tr('剪贴板','Clipboard')},{id:'visits',label:tr('本机访问','Local access')},{id:'security',label:tr('安全设置','Security')}]}/>
    </View>

    <If when={tab()==='devices'}>
      <View class={`flex-1 ${pagePadClass()} ${pageBottomClass()}`}>
        <View class="flex-1 rounded-2xl bg-surface border border-border overflow-hidden" style={{boxShadow:elevation("surface")}}>
          <View class={`${compact()?"min-h-[42px]":"min-h-[44px]"} px-[14px] flex-row items-center gap-[10px] border-b border-border bg-bg`}>
            <View class={`${compact()?"w-[260px]":"w-[300px]"} max-w-[72%]`}><SearchField testID="mesh-search" value={query()} onChange={v=>query.set(v)} placeholder={tr('搜索设备、账号或虚拟 IP','Search devices, accounts or mesh IP')}/></View>
            <View class="flex-1"/>
            <Label text={String(filtered().length)+" "+tr('台设备','devices')} muted size={11.5} tabular lines={1}/>
          </View>
          <If when={filtered().length>0}>
            <View class="min-h-[30px] px-[14px] flex-row items-center gap-3 border-b border-border">
              <View class="flex-1 min-w-0"><Text class="text-[10.5px] font-medium tracking-[0.3px] text-faint line-clamp-1">{tr('设备','Device')}</Text></View>
              <View class={ipWidthClass()}><Text class="text-[10.5px] font-medium tracking-[0.3px] text-faint line-clamp-1">{tr('虚拟 IP','Mesh IP')}</Text></View>
              <View class="w-[60px]"><Text class="text-[10.5px] font-medium tracking-[0.3px] text-faint line-clamp-1">{tr('状态','State')}</Text></View>
              <View class={actionsWidthClass()}/>
            </View>
          </If>
          <List each={filtered()} keyExtractor={(d:any)=>d.id} class="flex-1" separator={<View class="h-[1px] bg-grid"/>} empty={<View class="flex-1 justify-center">{deviceEmpty()}</View>}>
            {(device)=><View testID={"mesh-device-"+device().id} class={`flex-row items-center min-h-[52px] px-[14px] gap-3 bg-surface hover:bg-hover ${MOTION_CLASS}`}>
              <Row gap={9} style={{flex:1,minWidth:0}}>
                <StatusDot on={!!device().online} size={7} color={blocked().includes(device().id)?colors().danger:device().online?colors().success:colors().faint}/>
                <View class="flex-1 min-w-0 gap-[2px]">
                  <Label text={device().name+(device().id===s().self?.id?tr(' · 本机',' · This device'):'')} weight={500} size={13} lines={1} tooltip={device().name+(device().id===s().self?.id?tr(' · 本机',' · This device'):'')}/>
                  <Label text={device().owner||device().login||''} muted size={11.5} lines={1} tooltip={device().owner||device().login||''}/>
                </View>
              </Row>
              <View class={ipWidthClass()}><Label text={deviceIP(device())||'—'} muted size={12} tabular lines={1} tooltip={deviceIP(device())}/></View>
              <View class="w-[60px]"><Label text={blocked().includes(device().id)?tr('已封禁','Blocked'):device().online?tr('在线','Online'):tr('离线','Offline')} color={blocked().includes(device().id)?colors().danger:device().online?colors().success:colors().muted} size={12} lines={1}/></View>
              <View class={`${actionsWidthClass()} flex-row items-center justify-end gap-[2px] shrink-0`}>
                <If when={device().id!==s().self?.id}><Action testID={"mesh-connect-"+device().id} quiet label={tr('连接设备','Connect')} disabled={!device().online||blocked().includes(device().id)} onPress={()=>openQuick(device())}/></If>
                <Action quiet label={tr('复制 IP','Copy IP')} disabled={!deviceIP(device())} onPress={()=>copy(deviceIP(device()))}/>
                <Action quiet label={tr('详情','Details')} onPress={()=>detail.set(device())}/>
              </View>
            </View>}
          </List>
        </View>
      </View>
    </If>

    <If when={tab()==='clipboard'}>
      <Scroll class="flex-1" contentClass={`${pagePadClass()} ${pageBottomClass()} gap-3`}>
        <Group>
          <InfoRow icon="copy" active={!!clip().enabled} tone="success"
            title={tr('共享剪贴板','Clipboard sharing')}
            description={tr('开启后，同组网内同样开启此开关的 Gopurr 设备自动互通；支持纯文本、图片与最高 500 MiB 文件（文件在后台接收完成后可直接粘贴），不保留历史记录','When enabled, syncs automatically with mesh devices that turn this on; supports text, images, and files up to 500 MiB (files become pasteable after background receipt), zero history')}>
            <Toggle testID="mesh-clipboard-enable" checked={!!clip().enabled} disabled={busy()||(!s().running&&!clip().enabled)}
              onChange={enabled=>void work(async()=>{await p.call('desktop.clipboard.enable',{enabled});})}/>
          </InfoRow>
          <InfoRow icon="up" active={!!clip().enabled&&clip().autoSend!==false} tone="accent"
            title={tr('自动发送','Auto-send')}
            description={tr('开启后每次复制自动发送；关闭后用设备行的「发送当前」手动发送','When on, every copy sends automatically; when off, use the peer row’s Send current')}>
            <Toggle testID="mesh-clipboard-auto-send" checked={clip().autoSend!==false} disabled={busy()||!clip().enabled}
              onChange={autoSend=>void work(async()=>{await p.call('desktop.clipboard.enable',{enabled:true,autoSend});})}/>
          </InfoRow>
        </Group>
        <If when={!!clip().error}><Feedback text={clip().error} danger/></If>
        <If when={!!clip().enabled && !!clip().lastActivity}><Feedback text={clip().lastActivity}/></If>
        <If when={!!clip().enabled && !!clip().pendingFile}>
          <Group>
            <InfoRow icon="profiles" active tone="accent"
              title={clip().pendingFile.fileName||tr('待接收文件','Incoming file')}
              description={clip().pendingFile.ready
                ?tr(`来自 ${clip().pendingFile.fromDevice} · ${formatClipBytes(clip().pendingFile.size)} · 已就绪，可直接粘贴，或保存到 Downloads/Gopurr`,`From ${clip().pendingFile.fromDevice} · ${formatClipBytes(clip().pendingFile.size)} · Ready to paste, or save to Downloads/Gopurr`)
                :tr(`来自 ${clip().pendingFile.fromDevice} · ${formatClipBytes(clip().pendingFile.size)} · 正在接收，完成后可直接粘贴`,`From ${clip().pendingFile.fromDevice} · ${formatClipBytes(clip().pendingFile.size)} · Receiving; paste becomes available when ready`)}>
              <View class="flex-row items-center gap-2 shrink-0">
                <Action testID="mesh-clip-save-file" primary label={tr('保存到下载','Save to Downloads')} disabled={busy()}
                  onPress={()=>void work(async()=>{const res=await p.call<any>('desktop.clipboard.saveFile',{token:clip().pendingFile.token});notice.set(tr(`已保存：${res.savedPath||res.fileName}`,`Saved: ${res.savedPath||res.fileName}`));})}/>
                <Action testID="mesh-clip-dismiss-file" label={tr('忽略','Dismiss')} disabled={busy()}
                  onPress={()=>void work(async()=>{await p.call('desktop.clipboard.dismissFile',{token:clip().pendingFile.token});})}/>
              </View>
            </InfoRow>
          </Group>
        </If>
        <If when={!!clip().enabled}>
          <Row justify="space-between" style={{paddingHorizontal:2}}>
            <Label text={tr('组网设备','Mesh devices')} weight={600} size={12} muted lines={1}/>
            <Label text={String(clipPeers().length)+" "+tr('台设备','devices')} muted size={11.5} tabular lines={1}/>
          </Row>
          <If when={clipPeers().length>0}>
            <Group>
              <Each of={clipPeers()} key={(peer:any)=>peer.deviceId}>
                {(peer:any)=><GroupRow gap={12}>
                  <StatusDot on={!!peer().online} size={7} color={peer().blocked?colors().danger:peer().online?colors().success:colors().faint}/>
                  <View class="flex-1 min-w-0 gap-[2px]">
                    <Label text={peer().name} weight={500} size={13} lines={1} tooltip={peer().name}/>
                    <Label text={peerClipStatus(peer())} muted size={11.5} lines={1} tooltip={peerClipStatus(peer())} color={peer().pinMismatch?colors().danger:undefined}/>
                  </View>
                  <View class="flex-row items-center gap-[10px] shrink-0">
                    <If when={peer().pinMismatch}>
                      <Action testID={"clip-repair-"+peer().deviceId} quiet danger label={tr('重新配对','Re-pair')} disabled={busy()}
                        onPress={()=>void work(async()=>{await p.call('desktop.clipboard.peer.update',{deviceId:peer().deviceId,resetPin:true});})}/>
                    </If>
                    <If when={!peer().pinMismatch}>
                      <Action testID={"clip-send-"+peer().deviceId} quiet label={tr('发送当前','Send current')} disabled={busy()||!peer().online||peer().blocked||!clip().enabled}
                        onPress={()=>void work(async()=>{await p.call('desktop.clipboard.send',{deviceId:peer().deviceId});})}/>
                    </If>
                    <Select
                      testID={"clip-dir-"+peer().deviceId}
                      label={tr('同步方向','Direction')}
                      value={peerDirection(peer())}
                      disabled={busy()}
                      items={clipboardDirectionItems()}
                      onChange={dir=>void work(async()=>{await p.call('desktop.clipboard.peer.update',{deviceId:peer().deviceId,...directionFlags(dir)});})}
                    />
                  </View>
                </GroupRow>}
              </Each>
            </Group>
          </If>
          <If when={clipPeers().length===0}>
            <View class="min-h-[190px] rounded-2xl bg-surface border border-border justify-center" style={{boxShadow:elevation("surface")}}>
              <Empty icon="copy" title={tr('当前没有其他组网设备','No other mesh devices')}
                description={tr('在其他设备登录同一组网并开启「共享剪贴板」后，即可直接互相收发。','Sign in on another device and turn on Clipboard sharing to sync directly.')}/>
            </View>
          </If>
        </If>
      </Scroll>
    </If>

    <If when={tab()==='visits'}>
      <View class={`flex-1 ${pagePadClass()} ${pageBottomClass()} gap-3`}>
        <Group>
          <InfoRow icon="conns" title={tr('本机授权端口','Authorized local ports')} description={serviceProtocol(services())||tr('尚未授权任何端口','No ports authorized')}>
            <Action label={tr('编辑端口','Edit ports')} disabled={busy()} onPress={()=>openPorts(allowed())}/>
          </InfoRow>
        </Group>
        <Label text={tr('授权只放行组网流量，不会启动 SSH、远程桌面或屏幕共享服务。','Authorization permits mesh traffic; it does not start SSH, remote desktop or screen sharing.')} muted size={11.5} lines={2}/>
        <If when={!!m().monitorError}><Feedback text={m().monitorError} danger/></If>
        <If when={!!m().visits?.length}>
          <Row justify="space-between" style={{paddingHorizontal:2}}>
            <Label text={tr('访问记录','Access history')} weight={600} size={12} muted lines={1}/>
            <Action quiet label={tr('清空记录','Clear history')} disabled={busy()} onPress={()=>clear.set(true)}/>
          </Row>
          <Scroll class="flex-1" contentClass="gap-3 pb-[2px]">
            <Group>
              <Each of={m().visits??[]} key={(visit:any)=>[visit.deviceID,visit.remote,visit.local,visit.protocol].filter(Boolean).join('|')}>
                {(visit:any)=><GroupRow gap={12}>
                  <View class="flex-1 min-w-0 gap-[2px]">
                    <Label text={visit().device||visit().remote||tr('未知设备','Unknown device')} weight={500} size={13} lines={1} tooltip={visit().device||visit().remote||tr('未知设备','Unknown device')}/>
                    <Label text={[visit().owner||visit().login,visit().protocol,(visit().remote??'')+' → '+(visit().local??'')].filter(Boolean).join(' · ')} muted size={11.5} lines={1} tooltip={[visit().owner||visit().login,visit().protocol,(visit().remote??'')+' → '+(visit().local??'')].filter(Boolean).join(' · ')}/>
                  </View>
                  <If when={!!visit().active}><Label text={tr('活跃','Active')} color={colors().success} size={11} weight={600} lines={1}/></If>
                  <If when={!visit().active}><Label text={fmtTime(visit().lastSeen)} faint size={11.5} tabular lines={1}/></If>
                  <If when={!!visit().deviceID}><Action quiet danger={!blocked().includes(visit().deviceID)} label={blocked().includes(visit().deviceID)?tr('解除封禁','Unblock'):tr('封禁设备','Block device')} disabled={busy()} onPress={()=>void work(async()=>{await p.call('desktop.mesh.block',{id:visit().deviceID,blocked:!blocked().includes(visit().deviceID)});})}/></If>
                </GroupRow>}
              </Each>
            </Group>
          </Scroll>
        </If>
        <If when={!m().visits?.length}>
          <View class="flex-1 rounded-2xl bg-surface border border-border" style={{boxShadow:elevation("surface")}}>
            <Empty icon="activity" title={tr('暂无访问记录','No access history')} description={tr('记录显示到本机的组网连接，不代表远程登录成功。','Records show inbound mesh connections, not successful remote authentication.')}/>
          </View>
        </If>
      </View>
    </If>

    <If when={tab()==='security'}>
      <Scroll class="flex-1" contentClass={`${pagePadClass()} ${pageBottomClass()} gap-3`}>
        <Group>
          <InfoRow title={tr('启动时自动连接组网','Connect mesh on startup')} description={tr('使用本机保存的官方账号授权，不自动开放新端口','Use the saved authorization; no new ports are opened automatically')}>
            <Toggle checked={!!m().autoConnect} disabled={busy()} onChange={enabled=>void work(async()=>{await p.call('desktop.mesh.autoConnect',{enabled});})}/>
          </InfoRow>
          <InfoRow title={tr('入站访问保护','Inbound protection')} description={allowed()?tr('仅放行授权端口；可随时关闭全部入站访问','Only authorized ports are allowed; close all inbound access at any time'):tr('当前阻止其他设备访问本机','Other devices cannot currently access this machine')}>
            <Action label={tr('关闭入站访问','Close inbound access')} disabled={!allowed()||busy()} onPress={()=>action('shieldsUp')}/>
          </InfoRow>
          <InfoRow title={tr('封禁设备','Blocked devices')} description={tr('封禁在本机生效，不会把设备移出官方网络','Blocks apply on this machine; devices remain in the tailnet')}>
            <Label text={String(blocked().length)} muted tabular size={12}/>
          </InfoRow>
          <Each of={blocked()}>
            {(id)=><GroupRow gap={12}>
              <FieldLabel title={devices().find(d=>d.id===id())?.name??id()}/>
              <Action label={tr('解除封禁','Unblock')} disabled={busy()} onPress={()=>void work(async()=>{await p.call('desktop.mesh.block',{id:id(),blocked:false});})}/>
            </GroupRow>}
          </Each>
        </Group>
        <Group>
          <InfoRow title={tr('官方设备管理','Official device management')}>
            <Action label={tr('打开管理台','Open admin')} onPress={()=>openURL('https://login.tailscale.com/admin/machines')}/>
          </InfoRow>
          <InfoRow title={tr('网络访问策略','Tailnet access policy')} description={tr('用官方 ACL 控制哪些成员可访问哪些设备','Use official ACLs to control access between members and devices')}>
            <Action label={tr('访问策略','Access policy')} onPress={()=>openURL('https://login.tailscale.com/admin/acls')}/>
          </InfoRow>
          <InfoRow title={tr('设备审批','Device approval')}>
            <Action label={tr('审批设置','Approval settings')} onPress={()=>openURL('https://login.tailscale.com/admin/settings/device-management')}/>
          </InfoRow>
        </Group>
        <If when={!!s().health?.length}><Feedback text={s().health.join('\n')}/></If>
      </Scroll>
    </If>

    <Modal title={tr('组网连接设置','Mesh connection setup')} open={guide()} onClose={()=>guide.set(false)} error={error()||m().error||p.snapshot().meshAccess?.prepareError} width={620} footer={()=><Row justify="flex-end"><Action label={tr('完成','Done')} onPress={()=>guide.set(false)}/></Row>}>
      <Group>
        <InfoRow title={tr('1 · 加入同一个网络','1 · Join the same tailnet')} description={tr('两台设备分别用官方账号登录，首次授权在浏览器完成。','Sign in on both devices with your official account; authorize in your browser.')}>
          <Action primary={!s().running} label={s().running?tr('已连接','Connected'):s().authURL?tr('浏览器登录','Browser login'):tr('连接并登录','Connect and sign in')} disabled={s().running||busy()} onPress={()=>void work(async()=>{if(s().authURL)await login();else await beginConnect();})}/>
        </InfoRow>
      </Group>
      <If when={s().state==='NeedsMachineAuth'}><Feedback text={tr('正在等待网络管理员批准此设备','Waiting for the network administrator to approve this device')}/></If>
      <If when={m().busy}><Row justify="flex-end"><Action label={tr('取消连接','Cancel connection')} onPress={()=>action('disconnect')}/></Row></If>
      <Group>
        <InfoRow title={tr('2 · 准备本机网络','2 · Prepare this machine')} description={tr('启用 TUN 自动路由和规则模式，使普通应用可访问组网 IP。','Enable TUN automatic routes and rule mode so apps can reach mesh IPs.')}>
          <Action label={accessReady()?tr('已准备','Prepared'):tr('准备访问','Prepare access')} disabled={accessReady()||busy()} onPress={()=>prepare.set(true)}/>
        </InfoRow>
      </Group>
      <Group>
        <GroupRow gap={14}>
          <View class="flex-1 min-w-0 gap-[2px]">
            <Label text={tr('3 · 选择设备并打开连接客户端','3 · Choose a device and open a client')} weight={500} size={13} lines={2}/>
            <Label text={tr('在线不代表端口可访问；端口检测通过也不代表远程登录成功。首次连接默认关闭本机入站访问。','Online status does not prove port reachability; a successful port check does not prove remote authentication. Local inbound access is closed on first connection.')} muted size={11.5} lines={3}/>
          </View>
        </GroupRow>
      </Group>
    </Modal>

    <Modal title={tr('授权本机服务端口','Authorize local service ports')} open={portsOpen()} onClose={()=>portsOpen.set(false)} error={error()||m().error||p.snapshot().meshAccess?.prepareError} footer={()=><Row justify="flex-end"><Action label={tr('取消','Cancel')} disabled={working()} onPress={()=>portsOpen.set(false)}/><Action primary label={allowAfterSave()?tr('保存并允许访问','Save and allow access'):tr('保存端口','Save ports')} disabled={working()||(allowAfterSave()&&!portDraft().trim())} onPress={()=>void work(async()=>{await p.call('desktop.mesh.services',{protocol:portDraft(),enabled:allowAfterSave()});portsOpen.set(false);})}/></Row>}>
      <Label text={tr('仅添加你确实需要开放的本机端口。授权不会启动系统服务；网络成员仍受官方 ACL 和本机封禁限制。','Authorize only the local ports you need. This does not start system services. Official ACLs and local device blocks still apply.')} muted lines={3}/>
      <Row wrap gap={6}>
        <Action label="SSH · TCP 22" onPress={()=>portDraft.set([...new Set([...portDraft().split(',').filter(Boolean),'22/tcp'])].join(','))}/>
        <Action label={tr('远程桌面 · TCP 3389','RDP · TCP 3389')} onPress={()=>portDraft.set([...new Set([...portDraft().split(',').filter(Boolean),'3389/tcp'])].join(','))}/>
        <Action label={tr('屏幕共享 · TCP 5900','VNC · TCP 5900')} onPress={()=>portDraft.set([...new Set([...portDraft().split(',').filter(Boolean),'5900/tcp'])].join(','))}/>
      </Row>
      <Field label={tr('协议与端口','Protocols and ports')} value={portDraft()} onChange={v=>portDraft.set(v)} placeholder="22/tcp,3389/tcp,5353/udp"/>
      <Toggle testID="mesh-allow-after-save" label={tr('保存后允许入站访问','Allow inbound access after saving')} checked={allowAfterSave()} onChange={v=>allowAfterSave.set(v)}/>
    </Modal>

    <Modal title={detail()?.name??tr('设备详情','Device details')} open={!!detail()} onClose={()=>detail.set(null)} footer={detail()?.id!==s().self?.id?()=><Row justify="flex-end"><Action label={blocked().includes(detail()?.id)?tr('解除封禁','Unblock'):tr('封禁设备','Block device')} danger={!blocked().includes(detail()?.id)} disabled={busy()} onPress={()=>void work(async()=>{await p.call('desktop.mesh.block',{id:detail()?.id,blocked:!blocked().includes(detail()?.id)});})}/><Action label={tr('连接设置','Connection settings')} onPress={()=>{openQuick(detail());detail.set(null);}}/></Row>:undefined}>
      <Group>
        <Each of={[[tr('账号','Account'),detail()?.owner||detail()?.login],[tr('系统','OS'),detail()?.os],['DNS',detail()?.dnsName],['IP',(detail()?.ips??[]).join('\n')],[tr('连接路径','Connection path'),detail()?.path],[tr('最后在线','Last seen'),fmtTime(detail()?.lastSeen)]]} key={(row:any)=>row[0]}>
          {(row)=><GroupRow gap={14} style={{alignItems:"flex-start"}}>
            <View class="w-[96px] shrink-0"><Label text={row()[0]??''} muted size={12} lines={1}/></View>
            <View class="flex-1 min-w-0"><Label text={row()[1]||'—'} size={12.5} lines={4}/></View>
          </GroupRow>}
        </Each>
      </Group>
    </Modal>

    <Modal testID="mesh-quick-dialog" closeTestID="mesh-quick-close" title={tr('连接','Connect')+" "+(quick()?.name??'')} open={!!quick()} onClose={()=>quick.set(null)} width={560} error={quickError()} footer={()=><Row justify="flex-end" gap={6}>
        <Action label={tr('复制地址','Copy address')} disabled={working()} onPress={()=>void work(async()=>{await nativeCall('desktop.clipboard.write',{text:deviceIP(quick())+':'+quickPort()});quickNotice.set(tr('连接地址已复制','Connection address copied'));},true)}/>
        <Action testID="mesh-quick-probe" label={tr('检测连接','Check connection')} disabled={working()||!s().running||!quick()?.online} onPress={()=>void work(async()=>{probe.set(await p.call('desktop.mesh.probe',{id:quick()?.id,protocol:quickKind(),port:Number(quickPort())}));},true)}/>
        <Action testID="mesh-quick-launch" primary label={tr('打开客户端','Open client')} disabled={working()||!s().running||!quick()?.online||!accessReady()} onPress={()=>void work(connectQuick,true)}/>
    </Row>}>
      <View testID="mesh-quick-content" class="gap-3">
        <Row gap={8} style={{minWidth:0}}>
          <StatusDot on={!!quick()?.online} size={6}/>
          <View class="flex-1 min-w-0"><Label text={[quick()?.owner||quick()?.login,deviceIP(quick()),quick()?.online?tr('设备在线','Device online'):tr('设备离线','Device offline')].filter(Boolean).join(' · ')} muted size={11.5} lines={1} tooltip={[quick()?.owner||quick()?.login,deviceIP(quick()),quick()?.online?tr('设备在线','Device online'):tr('设备离线','Device offline')].filter(Boolean).join(' · ')}/></View>
        </Row>
        <Tabs value={quickKind()} onChange={v=>{if(v===quickKind())return;quickKind.set(v);quickPort.set(String(({ssh:22,rdp:3389,vnc:5900} as any)[v]));probe.set(null);quickError.set('');quickNotice.set('');}} items={[{id:'ssh',label:'SSH'},{id:'rdp',label:tr('远程桌面','Remote desktop')},{id:'vnc',label:tr('屏幕共享','Screen sharing')}]}/>
        <Row gap={12} style={{alignItems:"flex-end"}}>
          <View class="w-[112px]"><Field label={tr('服务端口','Service port')} testID="mesh-quick-port" accessibilityLabel={tr('连接服务端口','Connection service port')} value={quickPort()} onChange={v=>{quickPort.set(v);probe.set(null);}}/></View>
          <If when={quickKind()==='ssh'}><View class="flex-1 min-w-0"><Field label={tr('用户名','Username')} testID="mesh-quick-user" accessibilityLabel={tr('SSH 用户名','SSH username')} value={quickUser()} onChange={v=>quickUser.set(v)} placeholder={tr('用户名（留空用客户端默认）','Username (client default if empty)')}/></View></If>
        </Row>
        <CheckboxControl testID="mesh-quick-remember" checked={remember()} onChange={({checked})=>remember.set(checked)} accessibilityLabel={tr('记住连接方式（不保存密码）','Remember connection settings (no passwords)')}
          class="flex-row items-center gap-2 min-h-[24px] focus-visible:outline-2 focus-visible:outline-accent focus-visible:rounded-[4px]"
          indicatorClass={`w-4 h-4 rounded-[4px] border items-center justify-center ${MOTION_CLASS} ${remember()?"border-accent bg-accent":"border-border bg-surface"}`}
          indicator={<If when={remember()}><Image src={checkMark} class="w-[13px] h-[13px]" style={{tintColor:colors().accentText}}/></If>}>
          <Label text={tr('记住连接方式（不保存密码）','Remember connection settings (no passwords)')} size={12}/>
        </CheckboxControl>
        <If when={!accessReady()}>
          <Feedback text={tr('请先准备本机网络，再打开客户端。连接设置草稿会保留。','Prepare this machine before opening a client. Your draft will be retained.')}/>
          <Row><Action label={tr('准备访问','Prepare access')} onPress={()=>prepare.set(true)}/></Row>
        </If>
        <If when={!!probe()}><Feedback text={probe()?.message??probe()?.state??''}/></If>
        <If when={!!quickNotice()}><Feedback text={quickNotice()}/></If>
        <Label text={tr('对方需开放相应端口并启动服务；客户端会独立验证账号和主机身份。远程桌面需本机已安装兼容客户端。','The peer must open the port and start its service. The client verifies the account and host identity. Remote desktop requires a compatible client.')} muted size={11} lines={3}/>
        <Row wrap gap={6}>
          <Action label={tr('仅保存设置','Save settings only')} disabled={working()} onPress={()=>void work(async()=>{await p.call('desktop.mesh.shortcut.save',quickParams());quickNotice.set(tr('连接设置已保存','Connection settings saved'));},true)}/>
          <Action label={tr('忘记设置','Forget settings')} disabled={working()||!p.snapshot().meshShortcuts?.[quick()?.id]} onPress={()=>void work(async()=>{await p.call('desktop.mesh.shortcut.forget',{id:quick()?.id});quickNotice.set(tr('已忘记连接设置','Connection settings forgotten'));},true)}/>
        </Row>
      </View>
    </Modal>

    <Modal title={tr('准备访问其他设备','Prepare access to other devices')} open={prepare()} onClose={()=>prepare.set(false)} error={error()||m().error||p.snapshot().meshAccess?.prepareError} footer={()=><Row justify="flex-end"><Action label={tr('取消','Cancel')} disabled={working()} onPress={()=>prepare.set(false)}/><Action primary label={tr('启用并准备','Enable and prepare')} disabled={working()} onPress={()=>void work(async()=>{await p.call('desktop.mesh.action',{action:'prepare'});prepare.set(false);})}/></Row>}>
      <Label text={tr('将启用 Gopurr TUN 自动路由并切换到规则模式；需要时安装自带的系统服务，系统会请求管理员授权。本机服务仍由访问开关单独控制。','Enable Gopurr TUN automatic routes and rule mode. Install the bundled system service if needed; macOS may ask for administrator authorization. Local services remain controlled by the inbound access switch.')} lines={4}/>
    </Modal>

    <Modal title={tr('清空本机访问记录？','Clear local access history?')} open={clear()} onClose={()=>clear.set(false)} footer={()=><Row justify="flex-end"><Action label={tr('取消','Cancel')} disabled={working()} onPress={()=>clear.set(false)}/><Action danger label={tr('清空记录','Clear history')} disabled={working()} onPress={()=>void work(async()=>{await p.call('desktop.mesh.action',{action:'clearHistory'});clear.set(false);})}/></Row>}>
      <Label text={tr('清空后无法恢复；已授权端口与封禁设置保留。','Cleared history cannot be recovered. Authorized ports and blocked devices are retained.')}/>
    </Modal>
  </View>;
}
export default MeshPage;
