import { cleanup, colorScheme, effect, Image, keymap, platform, signal, Text, View, windowSize } from 'nsh';
import type { ViewRef } from 'nsh';
import { Command, Popover } from 'nsh/base';
import type { CommandItem, CommandRef } from 'nsh/base';
import { colors } from '../theme';
import { elevation, material, tint } from './ui';
import chevron from '../../assets/icons/chevron-down.svg';
import check from '../../assets/icons/check.svg';

// A desktop selector always anchors its native list box beside the trigger
// and preserves highlight across 1s snapshot refreshes.
export function Select(p:{items:{value:string;title:string}[];value:string;onChange:(v:string)=>void;label?:string;disabled?:boolean;testID?:string}) {
  const open=signal(false),width=signal(116),items=signal<CommandItem[]>([]);
  let lastItems:CommandItem[]=[],lastValue='',trigger:ViewRef|undefined;
  effect(()=>{
    const src=p.items;
    const val=p.value;
    // Snapshots arrive each second. Identical options must not rebuild the
    // native rows, reset their highlight or replay an opening animation.
    if(val===lastValue && src.length===lastItems.length && src.every((item,i)=>lastItems[i].id===item.value && lastItems[i].label===item.title)) return;
    const next=src.map(item=>({id:item.value,label:item.title,checked:item.value===val}));
    lastItems=next;
    lastValue=val;
    items.set(next);
  });
  effect(()=>{if(p.disabled)open.set(false);});
  const close=()=>open.set(false);
  return <Popover open={open()} onOpenChange={({open:next})=>open.set(next&&!p.disabled)} placement="bottom" align="end" offset={4} margin={12}
    popupStyle={{minWidth:Math.max(150,width()),maxWidth:Math.min(340,windowSize().width-32),padding:5,borderWidth:1,borderColor:colors().border,borderRadius:10,boxShadow:elevation("popover"),...material("popover")}}
    onClose={()=>{}}
    trigger={<View testID={p.testID} ref={node=>{trigger=node;}} role="combobox" accessibilityLabel={p.label} accessibilityValue={{text:p.items.find(i=>i.value===p.value)?.title??p.value}} accessibilityState={{expanded:open(),disabled:!!p.disabled}} disabled={p.disabled}
      onLayout={({bounds})=>{if(bounds.size.width>0&&Math.abs(width()-bounds.size.width)>.5)width.set(bounds.size.width);}}
      style={{height:30,minHeight:30,minWidth:104,maxWidth:Math.min(320,windowSize().width-64),paddingHorizontal:10,paddingVertical:4,borderRadius:8,borderWidth:1,borderColor:open()?colors().accent:colors().border,backgroundColor:colors().inputBg,flexDirection:'row',alignItems:'center',justifyContent:'space-between',gap:10,opacity:p.disabled ? .4 : 1,transitionProperty:'border-color, background-color',transitionDuration:140}}
      hoverStyle={{backgroundColor:colors().hover,borderColor:open()?colors().accent:colors().selectedBorder}} focusVisibleStyle={{outlineWidth:2,outlineColor:colors().accent,outlineOffset:2}}>
      <Text style={{fontSize:12.5,color:colors().text,numberOfLines:1,flexShrink:1}}>{p.items.find(i=>i.value===p.value)?.title??p.value}</Text>
      <Image src={chevron} style={{width:12,height:12,tintColor:colors().muted}}/>
    </View>}>
    <If when={open()}><SelectOptions items={items} value={p.value} label={p.label} testID={p.testID} onClose={close} onChoose={id=>{close();if(id!==p.value)p.onChange(id);}}/></If>
  </Popover>;
}


function SelectOptions(p:{items:()=>CommandItem[];value:string;label?:string;testID?:string;onChoose:(id:string)=>void;onClose:()=>void}) {
  let list:CommandRef|undefined,current=p.value,focusFrame=0,prefix='',typedAt=0,ready=false;
  cleanup(()=>cancelAnimationFrame(focusFrame));
  // Initial native highlight events can arrive before the first display frame.
  // Keep the latest keyboard choice, including input received before setup.
  const highlight=(id:string)=>{current=id;list?.highlight(id);};
  const move=(delta:number)=>{const rows=p.items();if(!rows.length)return;const at=Math.max(0,rows.findIndex(v=>v.id===current));highlight(rows[(at+delta+rows.length)%rows.length].id);};
  // Bind for the lifetime of the popup so keys arriving before the first
  // frame (or on hosts without view focus) are never dropped. Once Command
  // takes native focus on desktop hosts, its own for_focus bindings handle
  // keys first (single step, no double-firing) and sync back via onHighlightChange.
  keymap.bind('down',()=>move(1));keymap.bind('up',()=>move(-1));
  keymap.bind('home',()=>{const first=p.items()[0];if(first)highlight(first.id);});
  keymap.bind('end',()=>{const rows=p.items();if(rows.length)highlight(rows[rows.length-1].id);});
  keymap.bind('enter',()=>p.onChoose(current));keymap.bind('space',()=>p.onChoose(current));
  keymap.bind('escape',p.onClose);
  for(const key of 'abcdefghijklmnopqrstuvwxyz0123456789')keymap.bind(key,()=>{const now=Date.now();prefix=(now-typedAt<600?prefix:'')+key;typedAt=now;const row=p.items().find(v=>v.label.toLowerCase().startsWith(prefix));if(row)highlight(row.id);});
  return (
<Command testID={p.testID?`${p.testID}-options`:undefined} ref={node=>{list=node;cancelAnimationFrame(focusFrame);focusFrame=requestAnimationFrame(()=>{const id=current;list?.focus();ready=true;highlight(id);});}} items={p.items()} searchable={false} accessibilityLabel={p.label} onHighlightChange={({highlighted})=>{if(ready&&highlighted)current=highlighted;}}
      listStyle={{maxHeight:Math.min(264,windowSize().height-96)}}
      itemClass={`focus:bg-[${colors().hover}] checked:bg-[${colors().selected}]`}
      itemStyle={{color:colors().text,fontSize:12.5,paddingHorizontal:9,paddingVertical:7,borderRadius:6}}
      renderItem={item=><View style={{flexDirection:'row',alignItems:'center',gap:12}}><Text tooltip={item.label} style={{flex:1,minWidth:0,fontSize:12.5,color:item.checked?colors().accent:colors().text,numberOfLines:1}}>{item.label}</Text><View style={{width:14,height:14}}><If when={item.checked}><Image src={check} style={{width:14,height:14,tintColor:colors().accent}}/></If></View></View>}
      onSelect={({id})=>p.onChoose(id)} onCancel={p.onClose}/>
  );
}
