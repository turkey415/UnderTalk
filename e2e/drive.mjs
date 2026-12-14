import puppeteer from 'puppeteer-core';
const [control, ...urls] = process.argv.slice(2);
const chrome = process.env.CHROME || '/usr/bin/google-chrome', shots = process.env.SHOTS;
const ok = (c, m) => { if (!c) throw new Error('FAILED: ' + m); console.log('ok  ', m); };
const browsers = [], pages = [];
const until = (p, f, m, ...a) => p.waitForFunction(f, { timeout: 30000, polling: 100 }, ...a).then(() => ok(true, m), async e => { if (shots) await p.screenshot({ path: shots + '/fail.png' }); ok(false, m + ': ' + e.message); });
const click = (p, t) => p.evaluate(t => { const b = [...document.querySelectorAll('button')].find(b => b.offsetParent && b.textContent.trim().startsWith(t)); if (!b) throw new Error('no button ' + t); b.click(); }, t);
const say = async (p, t) => { await p.type('#text', t); await p.keyboard.press('Enter'); };
async function join(i, name, key) {
  const p = pages[i];
  await p.waitForSelector('#setup:not([hidden])');
  await p.evaluate(() => ['name', 'server', 'key'].forEach(i => document.getElementById(i).value = ''));
  await p.type('#name', name); await p.type('#server', control); await p.evaluate(() => haveKey.open = true); await p.type('#key', key); await p.click('#join');
}
try {
  for (const u of urls) {
    // FIREFOX=1 puts the second person, who watches and controls, on Firefox.
    const b = process.env.FIREFOX && browsers.length === 1 ? await puppeteer.launch({ browser: 'firefox', executablePath: '/usr/bin/firefox', headless: true, defaultViewport: { width: 1280, height: 800 }, extraPrefsFirefox: { 'media.navigator.streams.fake': true, 'media.navigator.permission.disabled': true, 'media.autoplay.default': 0 } }) : await puppeteer.launch({ executablePath: chrome, headless: true, defaultViewport: { width: 1280, height: 800 }, args: ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream=display-media-type=monitor', '--autoplay-policy=no-user-gesture-required', '--disable-backgrounding-occluded-windows', '--disable-renderer-backgrounding'] });
    browsers.push(b); const p = await b.newPage(); pages.push(p);
    p.on('pageerror', e => { console.log('PAGE ERROR', e.message); process.exitCode = 1; });
    await p.goto(u);
    await p.evaluate(() => { window.video = async () => { let o; (await pc.getStats()).forEach(r => { if (r.type === 'inbound-rtp' && r.kind === 'video') o = r; }); return o || {}; }; window.countFrames = async () => (await video()).framesDecoded || 0; });
  }
  const [ann, bob, cat] = pages;
  await join(0, 'Ann', 'good-key'); await join(1, 'Bob', 'good-key');
  await until(ann, () => S.peers.some(p => p.name === 'Bob'), 'Ann sees Bob');
  await until(bob, () => S.peers.some(p => p.name === 'Ann'), 'Bob sees Ann');
  await say(ann, 'hello <b>there</b>');
  await until(bob, () => document.querySelector('#log').textContent.includes('hello <b>there</b>'), 'text arrives, as plain text');

  // voice
  await click(ann, 'Lobby'); await click(bob, 'Lobby');
  for (const [p, n] of [[ann, 'Ann'], [bob, 'Bob']]) await until(p, async () => {
    const q = S.peers.find(q => q.voice === 'Lobby'); if (!q || q.slot < 0) return false;
    let hit = false; (await slotRx[q.slot].getStats()).forEach(r => { if (r.type === 'inbound-rtp' && r.totalAudioEnergy > 0.001) hit = true; }); return hit;
  }, n + ' hears the other');

  // screen
  await click(ann, 'Share screen');
  await until(bob, () => S.peers.some(p => p.share.on && p.share.monitor), 'Bob sees that Ann shares');
  await click(bob, 'Watch');
  await until(bob, async () => V.videoWidth > 100 && await countFrames() > 30, 'Bob sees moving video');
  await join(2, 'Cat', 'good-key');
  await until(cat, () => S.status === 'online' && S.peers.length === 2, 'Cat joins');
  await until(cat, () => document.querySelector('#log').textContent.includes('hello'), 'Cat gets earlier messages');
  await click(cat, 'Watch');
  await until(cat, async () => V.videoWidth > 100 && await countFrames() > 30, 'a second viewer joins mid-share');
  for (const p of [bob, cat]) { const v = await p.evaluate(() => video()); ok(v.packetsLost === 0, `no false packet loss (${v.packetsLost} of ${v.packetsReceived})`); }

  // control: nothing before permission, refusal, then permission
  const r = await (await bob.$('#video')).boundingBox(), mx = r.x + r.width / 2, my = r.y + r.height / 2;
  await bob.mouse.click(mx, my);
  await click(bob, 'Request control');
  await until(ann, () => document.querySelector('#banner').textContent.includes('Bob wants to control'), 'Ann is asked');
  if (shots) await ann.screenshot({ path: shots + '/ask.png' });
  await click(ann, 'Deny');
  await until(bob, () => S.control.remoteState === '', 'a refusal reaches Bob');
  await click(bob, 'Request control');
  await until(ann, () => S.control.asking, 'Ann is asked again');
  await click(ann, 'Allow');
  await until(bob, () => S.control.remoteState === 'active', 'Bob has control');
  await click(cat, 'Request control');
  await until(cat, () => S.control.remoteState === '' && document.querySelector('#toast').textContent.includes('Someone else'), 'Cat is refused while Bob has control');
  await bob.mouse.click(mx, my);
  await bob.mouse.down(); await bob.mouse.down({ button: 'right' }); await bob.mouse.up({ button: 'right' }); await bob.mouse.up(); // two at once
  // Puppeteer's wheel doesn't reach the page in Firefox, which reports lines, not pixels.
  if (process.env.FIREFOX) await bob.evaluate(() => V.dispatchEvent(new WheelEvent('wheel', { deltaY: 3, deltaMode: 1, cancelable: true })));
  else await bob.mouse.wheel({ deltaY: 100 });
  await bob.keyboard.press('KeyA'); await bob.keyboard.down('ShiftLeft');
  await new Promise(r => setTimeout(r, 500));
  if (shots) { await bob.screenshot({ path: shots + '/control.png' }); await ann.screenshot({ path: shots + '/controlled.png' }); }
  await click(ann, 'Take back control');
  await until(bob, () => S.control.remoteState === '', 'Ann takes control back');
  await bob.mouse.click(mx, my); await bob.keyboard.press('KeyB');

  await click(ann, 'Stop sharing');
  await until(bob, () => document.querySelector('#stage').hidden, 'the view closes when sharing stops');
  // share again, same viewer
  await click(ann, 'Share screen');
  await until(bob, () => S.peers.some(p => p.share.on), 'Ann shares again');
  await bob.evaluate(async () => window.f0 = await countFrames());
  await click(bob, 'Watch');
  await until(bob, async () => await countFrames() > f0 + 30, 'video works the second time');
  await browsers[0].close();
  await until(bob, () => { const a = S.peers.find(p => p.name === 'Ann'); return a && !a.share.on && !a.voice; }, "closing Ann's window ends her share and voice");
} catch (e) { console.log(e.message); process.exitCode = 1; }
await Promise.all(browsers.map(b => b.close().catch(() => { })));
process.exit();
