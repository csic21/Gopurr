import { Image, signal, Text, View, windowSize } from 'nsh';
import { Select as NativeSelect } from 'nsh/base';
import { colors } from '../theme';
import { tr } from '../i18n';
import { elevation, material } from './ui';
import { TooltipBubble } from './tooltip';
import chevron from '../../assets/icons/chevron-down.svg';
import check from '../../assets/icons/check.svg';

// The desktop selector keeps its look while NSH owns the popup, keyboard,
// typeahead, search and combobox accessibility semantics.
export function Select(p: {
  items: { value: string; title: string }[];
  value: string;
  onChange: (v: string) => void;
  label?: string;
  disabled?: boolean;
  testID?: string;
  placement?: 'top' | 'bottom';
}) {
  const open = signal(false);
  return <NativeSelect
    items={p.items}
    value={p.value}
    onChange={({ value }) => { if (value !== null && value !== p.value) p.onChange(value); }}
    onOpenChange={({ open: next }) => open.set(next)}
    disabled={p.disabled}
    accessibilityLabel={p.label}
    presentation="popover"
    placement={p.placement ?? 'bottom'}
    cover={false}
    align="end"
    offset={4}
    margin={12}
    popupStyle={{
      minWidth: 150,
      maxWidth: Math.min(340, windowSize().width - 32),
      padding: 5,
      borderWidth: 1,
      borderColor: colors().border,
      borderRadius: 10,
      boxShadow: elevation('popover'),
      ...material('popover'),
    }}
    itemClass="group min-h-[30px] flex-row items-center gap-2 rounded-md px-2.5 py-1.5 focus:bg-hover selected:bg-selected disabled:opacity-40"
    itemStyle={{ fontSize: 12.5, color: colors().text }}
    empty={<View style={{ paddingHorizontal: 10, paddingVertical: 8 }}><Text style={{ fontSize: 12, color: colors().muted }}>{tr('没有可选项', 'No options')}</Text></View>}
    trigger={<View
      testID={p.testID}
      disabled={p.disabled}
      style={{
        height: 30,
        minHeight: 30,
        minWidth: 104,
        maxWidth: Math.min(320, windowSize().width - 64),
        paddingHorizontal: 10,
        paddingVertical: 4,
        borderRadius: 8,
        borderWidth: 1,
        borderColor: open() ? colors().accent : colors().border,
        backgroundColor: colors().inputBg,
        flexDirection: 'row',
        alignItems: 'center',
        justifyContent: 'space-between',
        gap: 10,
        opacity: p.disabled ? 0.4 : 1,
        transitionProperty: 'border-color, background-color',
        transitionDuration: 140,
      }}
      hoverStyle={{ backgroundColor: colors().hover, borderColor: open() ? colors().accent : colors().selectedBorder }}
      focusVisibleStyle={{ outlineWidth: 2, outlineColor: colors().accent, outlineOffset: 2 }}
    >
      <Text tooltip={open() ? undefined : <TooltipBubble text={p.items.find(i => i.value === p.value)?.title ?? p.value} />} style={{ fontSize: 12.5, color: colors().text, numberOfLines: 1, flexShrink: 1 }}>{p.items.find(i => i.value === p.value)?.title ?? p.value}</Text>
      <Image src={chevron} style={{ width: 12, height: 12, tintColor: colors().muted }} />
    </View>}
    renderItem={(item) => <View
      testID={p.testID ? `${p.testID}-option-${item.value}` : undefined}
      style={{ flexDirection: 'row', alignItems: 'center', gap: 12, flex: 1, minWidth: 0 }}
    >
      <Text tooltip={<TooltipBubble text={item.title} />} class="flex-1 min-w-0 text-text group-selected:text-accent" style={{ fontSize: 12.5, numberOfLines: 1 }}>{item.title}</Text>
      <View class="opacity-0 group-selected:opacity-100" style={{ width: 14, height: 14 }}>
        <Image src={check} style={{ width: 14, height: 14, tintColor: colors().accent }} />
      </View>
    </View>}
  />;
}
