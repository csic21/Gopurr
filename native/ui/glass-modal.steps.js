for(const size of [{width:1060,height:720},{width:840,height:560}]) {
 await app.setViewport(size.width,size.height);
 for(const scheme of ['light','dark']) {
  await app.setColorScheme(scheme);
  await app.screenshot(`native/ui/screenshots/glass-modal-${scheme}-${size.width}x${size.height}.png`);
 }
}
