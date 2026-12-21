await app.setViewport(1200,720);
for(const scheme of ['light','dark']) {
 await app.setColorScheme(scheme);
 await app.screenshot(`native/ui/screenshots/glass-probe-${scheme}-1200x720.png`);
}
