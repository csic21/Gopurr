// 1060x720 batch; 840x560 runs in desktop-render-compact.steps.js to stay well under NSH's 30s step budget.
for (const size of [{width:1060,height:720}]) {
 await app.setViewport(size.width,size.height);
 for(const scheme of ['light','dark']) {
  await app.setColorScheme(scheme);
  for(const page of ['overview','subs','proxies','conns','mesh','rules','logs','settings']) {
   await app.press(`id:desktop-nav-${page}`);
   await app.screenshot(`native/ui/screenshots/desktop-${page}-${scheme}-${size.width}x${size.height}.png`);
  }
 }
}
