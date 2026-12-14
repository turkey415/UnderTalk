import puppeteer from 'puppeteer-core';
const [control, tail, ...urls] = process.argv.slice(2), shots = process.env.SHOTS;
const ok = (c, m) => { if (!c) throw new Error('FAILED: ' + m); console.log('ok  ', m); };
const b = await puppeteer.launch({ executablePath: process.env.CHROME || '/usr/bin/google-chrome', headless: true, defaultViewport: { width: 1280, height: 800 } });
const open = async u => { const p = await (await b.createBrowserContext()).newPage(); p.on('pageerror', e => { console.log('PAGE ERROR', e.message); process.exitCode = 1; }); await p.goto(u); return p; };
const until = (p, f, m, ...a) => p.waitForFunction(f, { timeout: 45000, polling: 100 }, ...a).then(() => ok(true, m), async e => { if (shots) await p.screenshot({ path: shots + '/fail.png' }); ok(false, m + ': ' + e.message); });
const shot = (p, n) => shots && p.screenshot({ path: `${shots}/${n}.png` });
const ask = async (p, name) => { await p.waitForSelector('#setup:not([hidden])'); await p.type('#name', name); await p.evaluate(c => server.value = c, control); await p.click('#join'); };
const inRow = (p, name, sel) => p.evaluate((n, s) => [...document.querySelectorAll('#j-rows tr')].find(r => r.querySelector('b')?.textContent === n).querySelector(s).click(), name, sel);
try {
  const [ann, bob, cat, dan] = await Promise.all(urls.map(open));
  ok(await ann.evaluate(() => document.getElementById('join').textContent) === 'Ask to join', 'asking is the default');
  await until(dan, () => document.getElementById('server').value === 'https://khan.thegxl.com', 'the server is filled in');
  await ask(ann, 'Ann');
  await until(ann, () => S.access?.sent, 'the request is sent');
  await shot(ann, 'asking');
  const admin = await open(tail);
  await admin.waitForSelector('#gate:not([hidden])');
  await admin.type('#lu', 'boss'); await admin.type('#lp', 'correct horse 1'); await admin.keyboard.press('Enter');
  await until(admin, () => document.querySelector('#att').textContent.includes('Ann wants to join'), 'UnderTail flags it');
  await admin.click('[data-v=approvals]');
  await until(admin, () => document.querySelector('#j-rows').textContent.includes('Ann'), 'it is on the Approvals page');
  ok(await admin.evaluate(c => document.querySelector('#j-rows').textContent.includes(c), await ann.evaluate(() => S.access.check)), 'both sides show the same check code');
  ok(await admin.evaluate(() => !document.querySelector('#j-policy').hidden), 'it warns that there is no access policy');
  await shot(admin, 'approvals');
  await inRow(admin, 'Ann', '[data-ja]');
  await until(ann, () => S.status === 'online', 'Ann gets in');

  await ask(bob, 'Bob');
  await until(admin, () => document.querySelector('#j-rows').textContent.includes('Bob'), 'Bob shows up without a reload');
  await inRow(admin, 'Bob', '[data-jd]');
  await until(bob, () => S.status === 'setup' && S.error.includes('turned down'), 'Bob is told no');

  await ask(cat, 'Cat');
  await until(cat, () => S.access?.sent, 'Cat asks');
  await cat.evaluate(() => fetch('/test-forget?code=' + S.access.code));
  await until(admin, () => document.querySelector('#j-rows').textContent.includes('Cat'), 'Cat shows up');
  await inRow(admin, 'Cat', '[data-ja]');
  await until(admin, () => document.querySelector('#j-rows').textContent.includes('approved, joins when'), 'a yes after the code ran out is remembered');
  await until(cat, () => S.status === 'online', 'Cat gets in with a fresh code');
  await until(cat, () => S.peers.some(p => p.name === 'Ann'), 'Cat sees Ann');

  await ask(dan, 'Dan');
  await until(dan, () => S.access && !S.access.sent && !document.querySelector('#sendCode').hidden, 'Dan gets a code to send by hand');
  await admin.evaluate(c => { document.querySelector('#j-code').value = c; document.querySelector('#j-user').value = 'old:boss'; document.querySelector('#j-form button').click(); }, await dan.evaluate(() => S.access.code));
  await until(dan, () => S.status === 'online', 'a pasted code gets Dan in');
} catch (e) { console.log(e.message); process.exitCode = 1; }
await b.close();
process.exit();
