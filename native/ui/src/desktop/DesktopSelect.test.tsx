import { expect, open, test } from 'nsh/test';
import { desktopFixtureTransport } from './fixture';

function fixture() {
  const dispatch=desktopFixtureTransport('en');
  return {handlers:{'desktop.window.dirty':()=>{},'desktop.dispatch':async(data:unknown)=>{
    const r=data as {method:string;params:any};
    return {result:JSON.parse(JSON.stringify(await dispatch(r.method,r.params)))};
  }}};
}

for(const platform of ['ios','macos','windows'] as const) {
  test(`desktop policy selector stays open through snapshots on ${platform}`,async()=>{
    const app=await open('../../Desktop.tsx',{host:fixture(),platform,width:840,height:560,locale:'en-US'});
    await app.press('id:feature-policy-dns');
    await app.waitFor('id:feature-policy-dns-option-true');
    await app.keyboard.press('down');
    await app.wait(2200);
    expect(app.shows('id:feature-policy-dns-option-true')).toBe(true);
    await app.keyboard.press('enter');
    await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==='desktop.features.policy'));
    const r=app.host.calls().find(c=>(c.data as any)?.method==='desktop.features.policy');
    expect((r?.data as any)?.params).toEqual({kind:'dns',enabled:true});
    await app.waitFor('id:feature-policy-dns-option-true',{state:'gone'});
  });
}

test('desktop policy cancellation does not change configuration',async()=>{
  const app=await open('../../Desktop.tsx',{host:fixture(),platform:'ios',width:1060,height:720,locale:'en-US'});
  await app.press('id:feature-policy-sniffer');await app.keyboard.press('down');await app.keyboard.press('escape');
  await app.waitFor('id:feature-policy-sniffer-option-true',{state:'gone'});
  expect(app.host.calls().some(c=>(c.data as any)?.method==='desktop.features.policy')).toBe(false);
  await app.press('id:feature-policy-dns');await app.press('text:Force off');
  await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==='desktop.features.policy'));
  expect((app.host.calls().find(c=>(c.data as any)?.method==='desktop.features.policy')?.data as any)?.params).toEqual({kind:'dns',enabled:false});
});


test('closing and reopening menus releases the previous keyboard bindings',async()=>{
  const app=await open('../../Desktop.tsx',{host:fixture(),platform:'ios',width:840,height:560,locale:'en-US'});
  await app.press('id:feature-policy-dns');await app.keyboard.press('down');await app.keyboard.press('escape');
  await app.press('id:feature-policy-sniffer');await app.keyboard.press('end');await app.keyboard.press('enter');
  await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==='desktop.features.policy'));
  await app.press('id:feature-policy-dns');await app.keyboard.press('down');await app.keyboard.press('enter');
  await app.waitUntil(()=>app.host.calls().filter(c=>(c.data as any)?.method==='desktop.features.policy').length===2);
  expect(app.host.calls().filter(c=>(c.data as any)?.method==='desktop.features.policy').map(c=>(c.data as any).params)).toEqual([{kind:'sniffer',enabled:false},{kind:'dns',enabled:true}]);
});

test('Escape closes a selector inside an editor while retaining the editor',async()=>{
  const app=await open('../../Desktop.tsx',{host:fixture(),platform:'ios',width:840,height:560,locale:'en-US'});
  await app.press('id:feature-settings-dns');await app.press('id:dns-source');
  await app.wait(2200);expect(app.shows('id:dns-source-option-custom')).toBe(true);
  await app.keyboard.press('escape');
  await app.waitFor('id:dns-source-option-custom',{state:'gone'});expect(app.shows('id:dns-source')).toBe(true);
});

for(const platform of ['ios','macos','windows'] as const) {
  test(`late initialization preserves current keyboard input on ${platform}`,async()=>{
    const app=await open('../../previews/SelectInitializationPreview.tsx',{platform,width:840,height:560,clock:{}});
    await app.press('id:delayed-select');
    await app.keyboard.press('down');
    await app.clock!.runFor(250);
    await app.keyboard.press('enter');
    expect(app.shows('text:choice:true')).toBe(true);
    await app.press('id:delayed-select');
    await app.keyboard.press('down');
    await app.clock!.runFor(250);
    await app.keyboard.press('enter');
    expect(app.shows('text:choice:false')).toBe(true);
    await app.press('id:delayed-select');
    await app.clock!.runFor(250);
    await app.keyboard.press('up');await app.keyboard.press('enter');
    expect(app.shows('text:choice:true')).toBe(true);
  });
}

test('desktop selector on macOS steps once per arrow after focusing Command and works after text input',async()=>{
  const app=await open('../../Desktop.tsx',{host:fixture(),platform:'macos',width:1060,height:720,locale:'en-US'});
  await app.press('id:feature-policy-dns');
  await app.waitFor('id:feature-policy-dns-option-true');
  await app.wait(60);
  await app.keyboard.press('down');
  await app.keyboard.press('enter');
  await app.waitUntil(()=>app.host.calls().some(c=>(c.data as any)?.method==='desktop.features.policy'));
  const first=app.host.calls().find(c=>(c.data as any)?.method==='desktop.features.policy');
  expect((first?.data as any)?.params).toEqual({kind:'dns',enabled:true});
  await app.waitFor('id:feature-policy-dns-option-true',{state:'gone'});

  // Opening a selector while a SearchField has focus moves focus into the popup cleanly.
  await app.press('id:desktop-nav-logs');
  await app.waitFor('id:logs-search');
  await app.type('id:logs-search','dns');
  await app.press('label:Log level');
  await app.waitFor('text:debug');
  await app.wait(60);
  await app.keyboard.press('down');
  await app.keyboard.press('enter');
  await app.waitFor('text:debug');
  expect(app.value('id:logs-search')).toBe('dns');
});
