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
    await p.evaluate(() => { window.video = async () => { const t = tiles.find(t => t.kind === 'screen'); let o; if (t?.rx) (await t.rx.getStats()).forEach(r => { if (r.type === 'inbound-rtp') o = r; }); return o || {}; }; window.view = kind => tiles.find(t => t.kind === kind)?.video; window.countFrames = async () => (await video()).framesDecoded || 0; });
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
  await until(bob, async () => view('screen')?.videoWidth > 100 && await countFrames() > 30, 'Ann\'s screen opens for Bob by itself');
  await until(ann, () => !document.querySelector('#self').hidden && selfScreen.videoWidth > 100 && selfScreen.currentTime > 0.5 && seenBy.textContent === 'Seen by Bob', 'Ann sees a live preview and who is watching');
  await join(2, 'Cat', 'good-key');
  await until(cat, () => S.status === 'online' && S.peers.length === 2, 'Cat joins');
  await until(cat, () => document.querySelector('#log').textContent.includes('hello'), 'Cat gets earlier messages');
  await until(cat, async () => view('screen')?.videoWidth > 100 && await countFrames() > 30, 'a second viewer joins mid-share');
  for (const p of [bob, cat]) { const v = await p.evaluate(() => video()); ok(v.packetsLost === 0, `no false packet loss (${v.packetsLost} of ${v.packetsReceived})`); }

  // several pictures at once
  await click(cat, 'Share screen'); await click(cat, 'Camera');
  await until(bob, async () => { if (S.watching.length !== 3) return false; for (const t of tiles.filter(t => t.key)) { let n = 0; (await t.rx.getStats()).forEach(r => { if (r.type === 'inbound-rtp') n = r.framesDecoded; }); if (n < 20) return false; } return true; }, 'Bob sees two screens and a camera at once');
  ok(await bob.evaluate(() => tiles.filter(t => t.box.classList.contains('big')).length === 1 && tiles.find(t => t.key === keyOf(S.peers.find(p => p.name === 'Cat').ip, 'cam')).video.videoWidth > 100), 'one is large');
  if (shots) await bob.screenshot({ path: shots + '/three.png' });
  await bob.evaluate(() => tiles.find(t => t.kind === 'cam').hide.click());
  await until(bob, () => S.watching.length === 2 && [...document.querySelectorAll('button')].some(b => b.textContent === 'Show camera'), 'Bob hides the camera');
  await new Promise(r => setTimeout(r, 4000));
  ok(await bob.evaluate(() => S.watching.length) === 2, 'it stays hidden');
  await click(bob, 'Show camera');
  await until(bob, () => S.watching.length === 3, 'and comes back');
  if (shots) await cat.screenshot({ path: shots + '/selfview.png' });
  await click(cat, 'Camera on'); await click(cat, 'Stop sharing');
  await until(bob, () => S.watching.length === 1 && cam.textContent === 'Camera', 'both close when Cat stops');
  await until(cat, () => document.querySelector('#self').hidden, "Cat's preview closes");

  // control: nothing before permission, refusal, then permission
  const r = await (await bob.$('.tile.big video')).boundingBox(), mx = r.x + r.width / 2, my = r.y + r.height / 2;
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
  await until(bob, async () => await countFrames() > f0 + 30, 'video works the second time');
  await browsers[0].close();
  await until(bob, () => { const a = S.peers.find(p => p.name === 'Ann'); return a && !a.share.on && !a.voice; }, "closing Ann's window ends her share and voice");
} catch (e) { console.log(e.message); process.exitCode = 1; }
await Promise.all(browsers.map(b => b.close().catch(() => { })));
process.exit();
