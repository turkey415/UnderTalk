'use strict';
const $ = id => document.getElementById(id);
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
let ws, S = null, channel = 'general', msgs = [], pc, micTx, mic = null;
// What we send: the stream, its WebRTC sender, the rate we want and the rate we're at.
const out = { screen: { scale: 1 }, cam: { scale: 1 } };
const slotRx = {}, audioEls = {}, vols = {}, talking = {};

const send = m => ws?.readyState === 1 && ws.send(JSON.stringify(m));
let toastT;
function toast(t) { $('toast').textContent = t; $('toast').classList.add('on'); clearTimeout(toastT); toastT = setTimeout(() => $('toast').classList.remove('on'), 4500); }

function connect() {
  ws = new WebSocket(`ws://${location.host}/ws`);
  ws.onopen = () => { msgs = []; startPC(); };
  ws.onclose = e => {
    stopShare(false); stopCam(false); stopMic(); S && (S.watching = []); drawTiles();
    if (e.code === 4000) { document.body.textContent = 'UnderTalk is open in another window. Reload to use it here.'; return; }
    setTimeout(connect, 1500);
  };
  ws.onmessage = async e => {
    const m = JSON.parse(e.data);
    if (m.t === 'state') { S = m; render(); }
    else if (m.t === 'msgs') { msgs.push(...m.msgs); msgs.sort((a, b) => a.ts - b.ts); renderLog(); }
    else if (m.t === 'answer') await pc.setRemoteDescription({ type: 'answer', sdp: m.sdp });
    else if (m.t === 'error' || m.t === 'notice') toast(m.text);
    else if (m.t === 'slow') slower(out[m.kind]);
  };
}

// ---------- media: one connection, to UnderTalk on this PC ----------
async function startPC() {
  pc?.close();
  const p = pc = new RTCPeerConnection();
  micTx = p.addTransceiver('audio', { direction: 'sendonly' });
  for (let i = 0; i < 8; i++) p.addTransceiver('audio', { direction: 'recvonly' });
  out.screen.tx = p.addTransceiver('video', { direction: 'sendonly' });
  out.cam.tx = p.addTransceiver('video', { direction: 'sendonly' });
  for (let i = 0; i < TILES; i++) p.addTransceiver('video', { direction: 'recvonly' });
  p.ontrack = e => {
    const id = e.streams[0].id;
    if (id.startsWith('video')) { const t = tiles[+id.slice(5)]; try { e.receiver.jitterBufferTarget = 0; } catch { } t.rx = e.receiver; t.video.srcObject = e.streams[0]; return; }
    const n = +id.slice(4);
    slotRx[n] = e.receiver;
    audioEls[n]?.remove();
    const a = audioEls[n] = el('audio'); a.autoplay = true; a.srcObject = e.streams[0]; $('audios').append(a);
  };
  p.onconnectionstatechange = () => { if (p === pc && p.connectionState === 'failed') { toast('Audio/video link restarted'); startPC().then(reattach); } };
  await p.setLocalDescription(await p.createOffer());
  send({ t: 'offer', sdp: p.localDescription.sdp, camMid: out.cam.tx.mid });
}
async function reattach() {
  if (mic) await micTx.sender.replaceTrack(mic.getAudioTracks()[0]);
  for (const o of Object.values(out)) if (o.stream) { await o.tx.sender.replaceTrack(o.stream.getVideoTracks()[0]); await setRate(o, o.want); }
}

async function joinRoom(room) {
  if (room && !mic) {
    try { mic = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true } }); }
    catch (e) { toast('No microphone: ' + e.message + '. You can still listen.'); }
    if (mic) { mic.getAudioTracks()[0].enabled = !S.me.muted; await micTx.sender.replaceTrack(mic.getAudioTracks()[0]); }
  }
  if (!room) stopMic();
  send({ t: 'voice', room });
}
function stopMic() { mic?.getTracks().forEach(t => t.stop()); mic = null; micTx?.sender.replaceTrack(null).catch(() => { }); }

// ---------- sharing our screen ----------
async function startShare() {
  const [mbps, fps, width] = $('quality').value.split(',').map(Number);
  let s;
  try { s = await navigator.mediaDevices.getDisplayMedia({ video: { frameRate: { ideal: fps, max: fps }, cursor: 'always', displaySurface: 'monitor' }, audio: false }); }
  catch (e) { if (e.name !== 'NotAllowedError') toast('Could not share: ' + e.message); return; }
  const o = out.screen; o.stream = s;
  const track = s.getVideoTracks()[0];
  track.contentHint = fps > 30 ? 'motion' : 'detail';
  track.onended = () => stopShare(true);
  await o.tx.sender.replaceTrack(track);
  const t = track.getSettings(); // the real size; scaling happens in the encoder
  o.want = mbps * 1e6;
  await setRate(o, o.want, Math.max(1, (t.width || width) / width));
  preview();
  send({ t: 'share', share: { on: true, w: t.width || 0, h: t.height || 0, monitor: t.displaySurface === 'monitor' } });
}
function stop(o) {
  if (!o.stream) return false;
  o.stream.getTracks().forEach(t => { t.onended = null; t.stop(); }); o.stream = null;
  o.tx.sender.replaceTrack(null).catch(() => { });
  preview();
  return true;
}
function stopShare(tell) { if (stop(out.screen) && tell) send({ t: 'share', share: { on: false } }); }
async function startCam() {
  let s;
  try { s = await navigator.mediaDevices.getUserMedia({ video: { width: { ideal: 1280 }, height: { ideal: 720 }, frameRate: { ideal: 30 } } }); }
  catch (e) { toast('No camera: ' + e.message); return; }
  const o = out.cam; o.stream = s;
  s.getVideoTracks()[0].onended = () => stopCam(true);
  await o.tx.sender.replaceTrack(s.getVideoTracks()[0]);
  o.want = 1.5e6; await setRate(o, o.want);
  preview();
  send({ t: 'cam', on: true });
}
function stopCam(tell) { if (stop(out.cam) && tell) send({ t: 'cam', on: false }); }
// The small window with what the others see of us.
function preview() {
  for (const [k, id] of [['screen', 'selfScreen'], ['cam', 'selfCam']]) { const v = $(id); if (v.srcObject !== (out[k].stream || null)) { v.srcObject = out[k].stream || null; v.play().catch(() => { }); } v.parentNode.hidden = !out[k].stream; }
  $('self').hidden = !out.screen.stream && !out.cam.stream;
}
async function setRate(o, bps, scale = o.scale) {
  o.cur = bps; o.scale = scale;
  const p = o.tx.sender.getParameters();
  if (!p.encodings?.length) return;
  p.encodings[0].maxBitrate = Math.round(bps); p.encodings[0].scaleResolutionDownBy = scale;
  await o.tx.sender.setParameters(p).catch(e => console.warn(e));
}
// A viewer fell behind: back off now, then climb again slowly.
function slower(o) {
  const now = Date.now();
  if (!o?.stream || now - (o.slow || 0) < 2000) return;
  o.slow = now; setRate(o, Math.max(o.cur * .6, 3e5));
}
setInterval(() => { for (const o of Object.values(out)) if (o.stream && o.cur < o.want && Date.now() - (o.slow || 0) > 8000) setRate(o, Math.min(o.cur * 1.15, o.want)); }, 4000);

// ---------- watching and controlling ----------
// Screens and cameras open by themselves. Each tile belongs to one video track
// for good, because moving a playing video around the page interrupts it.
const TILES = 6, tiles = [], hiddenKeys = new Set(), asked = {};
let focusKey = '', V = null; // V: the video of the screen we control
const keyOf = (ip, kind) => ip + ' ' + kind;
for (let i = 0; i < TILES; i++) {
  const box = el('div', 'tile'), bar = el('div', 'bar'), name = el('span'), video = el('video');
  const control = el('button', 'control', 'Request control'), full = el('button', 'full', 'Full screen'), hide = el('button', 'hide', 'Hide');
  video.autoplay = video.muted = video.playsInline = true; video.tabIndex = 0;
  bar.append(name, control, full, hide); box.append(bar, video); box.hidden = true; $('stage').append(box);
  const t = { box, name, video, control, full, hide, key: '' }; tiles.push(t);
  control.onclick = () => { if (S.control.remoteState) { releaseAll(); send({ t: 'ctl', do: 'release' }); } else { focusKey = t.key; send({ t: 'ctl', do: 'request', peer: t.peer }); } };
  hide.onclick = () => { hiddenKeys.add(t.key); send({ t: 'watch', peer: t.peer, kind: t.kind, on: false }); if (document.fullscreenElement) document.exitFullscreen(); render(); };
  full.onclick = async () => {
    if (document.fullscreenElement) return document.exitFullscreen();
    await box.requestFullscreen(); navigator.keyboard?.lock?.().catch(() => { }); video.focus();
  };
  video.addEventListener('click', () => { if (!active()) { focusKey = focusKey === t.key && t.kind === 'cam' ? '' : t.key; drawTiles(); } });
}
// Ask for every picture on offer that we aren't showing and didn't hide.
function autoWatch() {
  const offered = new Set();
  for (const p of S.peers) for (const kind of ['screen', 'cam']) {
    if (!(kind === 'cam' ? p.cam : p.share.on)) continue;
    const k = keyOf(p.ip, kind); offered.add(k);
    if (hiddenKeys.has(k) || S.watching.some(w => keyOf(w.peer, w.kind) === k) || Date.now() - (asked[k] || 0) < 3000) continue;
    asked[k] = Date.now(); send({ t: 'watch', peer: p.ip, kind, on: true });
    setTimeout(() => S && S.status === 'online' && autoWatch(), 3100);
  }
  for (const k of hiddenKeys) if (!offered.has(k)) hiddenKeys.delete(k);
}
function drawTiles() {
  const list = S?.watching || [], c = S?.control || {};
  for (const [i, t] of tiles.entries()) {
    const w = list.find(w => w.slot === i), p = w && S.peers.find(p => p.ip === w.peer), key = w ? keyOf(w.peer, w.kind) : '';
    if (key && key !== t.key) t.video.play().catch(() => { });
    Object.assign(t, { key, peer: w?.peer, kind: w?.kind });
    t.box.hidden = !w;
    if (!w) continue;
    const mine = c.remote === w.peer && w.kind === 'screen', st = mine ? c.remoteState : '';
    if (st === 'active') focusKey = key;
    t.name.textContent = nameOf(w.peer) + (w.kind === 'cam' ? '' : st === 'active' ? "'s screen: you have control" : "'s screen");
    t.control.hidden = w.kind !== 'screen' || !p?.share.monitor || (!!c.remoteState && !mine);
    t.control.textContent = st === 'active' ? 'Give back control' : st === 'asked' ? 'Cancel request' : 'Request control';
    t.box.classList.toggle('active', st === 'active');
  }
  const shown = tiles.filter(t => t.key);
  // One large picture: the chosen one, else a shared screen. Cameras alone share the space.
  const big = shown.find(t => t.key === focusKey) || shown.find(t => t.kind === 'screen') || (shown.length === 1 ? shown[0] : null);
  for (const t of tiles) t.box.classList.toggle('big', t === big);
  $('stage').hidden = !shown.length;
  $('stage').className = big ? (shown.length > 1 ? 'focus' : 'one') : 'grid';
  $('stage').style.setProperty('--rest', Math.max(1, shown.length - 1));
  $('stage').style.setProperty('--cols', Math.ceil(Math.sqrt(shown.length)));
  V = c.remoteState === 'active' ? shown.find(t => t.peer === c.remote && t.kind === 'screen')?.video || null : null;
}
const active = () => !!V;
const input = i => send({ t: 'input', input: i });
function pos(e) {
  const r = V.getBoundingClientRect(), k = Math.min(r.width / V.videoWidth, r.height / V.videoHeight);
  const w = V.videoWidth * k, h = V.videoHeight * k;
  const x = (e.clientX - r.left - (r.width - w) / 2) / w, y = (e.clientY - r.top - (r.height - h) / 2) / h;
  return { x: Math.min(Math.max(x, 0), 1), y: Math.min(Math.max(y, 0), 1), inside: x >= 0 && x <= 1 && y >= 0 && y <= 1 };
}
const downKeys = new Set(), downBtns = new Set();
let moveEv = null, lastPos = { x: .5, y: .5 };
function flushMove() { const e = moveEv; moveEv = null; if (e && active()) { lastPos = pos(e); input({ k: 'move', x: lastPos.x, y: lastPos.y }); } }
// Every pointer event carries the full set of held buttons, so compare with
// what we last sent. That also covers a second button pressed during a drag.
function buttons(e) {
  for (const [bit, b] of [[1, 0], [4, 1], [2, 2]]) {
    const down = !!(e.buttons & bit);
    if (down === downBtns.has(b)) continue;
    const p = pos(e);
    if (down && !p.inside) continue;
    if (down) downBtns.add(b); else downBtns.delete(b);
    moveEv = null; lastPos = p; input({ k: down ? 'down' : 'up', b, x: p.x, y: p.y });
  }
}
let wx = 0, wy = 0;
for (const { video } of tiles) {
  const on = () => V === video;
  video.addEventListener('pointerdown', e => { if (!on()) return; e.preventDefault(); V.focus(); V.setPointerCapture(e.pointerId); buttons(e); });
  video.addEventListener('pointerup', e => { if (on()) buttons(e); });
  video.addEventListener('pointercancel', () => releaseAll());
  video.addEventListener('pointermove', e => { if (!on()) return; buttons(e); if (!moveEv) requestAnimationFrame(flushMove); moveEv = e; });
  video.addEventListener('contextmenu', e => { if (on()) e.preventDefault(); });
  video.addEventListener('wheel', e => {
    if (!on()) return; e.preventDefault();
    const u = e.deltaMode === 1 ? 3 : e.deltaMode === 2 ? 1 : 100;
    wx += e.deltaX / u; wy += e.deltaY / u;
    const dx = Math.trunc(wx), dy = Math.trunc(wy); wx -= dx; wy -= dy;
    if (dx || dy) input({ k: 'wheel', dx, dy });
  }, { passive: false });
  video.addEventListener('keydown', e => { if (!on()) return; e.preventDefault(); downKeys.add(e.code); input({ k: 'key', code: e.code, down: true }); });
  video.addEventListener('keyup', e => { if (downKeys.delete(e.code)) { e.preventDefault(); input({ k: 'key', code: e.code, down: false }); } });
  video.addEventListener('blur', releaseAll);
}
function releaseAll() {
  for (const c of downKeys) input({ k: 'key', code: c, down: false });
  for (const b of downBtns) input({ k: 'up', b, x: lastPos.x, y: lastPos.y });
  downKeys.clear(); downBtns.clear();
}
addEventListener('blur', releaseAll);

// ---------- drawing ----------
const nameOf = ip => S.peers.find(p => p.ip === ip)?.name || ip;
let wasActive = false;
function render() {
  const online = S.status === 'online';
  $('setup').hidden = online; $('app').hidden = !online;
  if (!online) {
    const j = S.status === 'joining', w = S.access;
    $('fields').hidden = !!w; $('waiting').hidden = !w;
    if (w) {
      $('waitText').textContent = w.approved ? 'Approved. Connecting…' : w.sent ? 'Your request was sent. You get in as soon as the admin approves it. Leave this open.' : "Couldn't send the request automatically. Send this code to the admin and leave this open.";
      $('checkCode').textContent = w.check; $('regCode').value = w.code; $('sendCode').hidden = w.sent;
    }
    $('join').disabled = j; joinLabel(); $('joinError').textContent = S.error || '';
    if (!$('name').value) $('name').value = S.me.name; if (!$('server').value) $('server').value = S.server;
    return;
  }
  $('meName').textContent = `${S.me.name} (${S.ip})`;
  $('channels').replaceChildren(...S.channels.map(c => { const b = el('button', '', '# ' + c); b.setAttribute('aria-current', c === channel); b.onclick = () => { channel = c; render(); renderLog(); }; return b; }));
  $('text').placeholder = 'Message #' + channel;
  const person = (p, voice) => {
    const d = el('div', 'person'); if (voice) { d.dataset.slot = p.slot ?? 'me'; const m = el('div', 'meter'); m.append(el('b'), el('b'), el('b')); d.append(m); }
    const n = el('span', '', p.name + (p.muted && p.voice ? ' (muted)' : '')); n.title = [p.user, p.host, p.ip].filter(Boolean).join(', '); d.append(n);
    if (voice && p.slot >= 0) {
      const v = el('input'); v.type = 'range'; v.max = 1; v.step = .05; v.value = vols[p.pub] ?? 1; v.setAttribute('aria-label', 'Volume for ' + p.name);
      v.oninput = () => { vols[p.pub] = +v.value; if (audioEls[p.slot]) audioEls[p.slot].volume = +v.value; }; d.append(v);
      if (audioEls[p.slot]) audioEls[p.slot].volume = vols[p.pub] ?? 1;
    }
    if (!voice && p.ip) for (const [kind, label, on] of [['screen', 'Show screen', p.share.on], ['cam', 'Show camera', p.cam]]) {
      const k = keyOf(p.ip, kind); if (!on || !hiddenKeys.has(k)) continue;
      const b = el('button', '', label); b.onclick = () => { hiddenKeys.delete(k); asked[k] = 0; if (kind === 'screen') focusKey = k; render(); }; d.append(b);
    }
    return d;
  };
  $('rooms').replaceChildren(...S.rooms.flatMap(r => {
    const on = S.me.voice === r, b = el('button', 'room', on ? r + ' (leave)' : r); b.setAttribute('aria-current', on); b.onclick = () => joinRoom(on ? '' : r);
    return [b, ...(on ? [person(S.me, true)] : []), ...S.peers.filter(p => p.voice === r).map(p => person(p, true))];
  }));
  $('people').replaceChildren(...(S.peers.length ? S.peers.map(p => person(p)) : [el('div', 'person empty', 'Nobody else yet')]));
  $('mute').setAttribute('aria-pressed', S.me.muted); $('mute').textContent = S.me.muted ? 'Muted' : 'Mute';
  $('share').textContent = S.me.share.on ? 'Stop sharing' : 'Share screen'; $('share').setAttribute('aria-pressed', S.me.share.on);
  $('qualityRow').hidden = S.me.share.on;

  $('cam').setAttribute('aria-pressed', S.me.cam); $('cam').textContent = S.me.cam ? 'Camera on' : 'Camera';
  const seen = [...new Set([...S.viewers.screen, ...S.viewers.cam])].map(nameOf);
  $('seenBy').textContent = seen.length ? 'Seen by ' + seen.join(', ') : 'Nobody is watching yet';
  autoWatch(); drawTiles();
  if (active() && !wasActive) { toast('You have control. Click the screen to type.'); V.focus(); }
  if (!active()) { downKeys.clear(); downBtns.clear(); }
  wasActive = active();

  const c = S.control, b = $('banner');
  b.hidden = !(c.asking || c.opening || c.granted); b.replaceChildren(); b.classList.toggle('live', !!c.granted);
  const btn = (t, cls, what, peer) => { const x = el('button', cls, t); x.onclick = () => send({ t: 'ctl', do: what, peer }); return x; };
  if (c.asking) b.append(el('span', '', `${nameOf(c.asking)} wants to control your mouse and keyboard. Only allow people you trust.`), btn('Allow', '', 'allow', c.asking), btn('Deny', 'primary', 'deny'));
  else if (c.opening) b.append(el('span', '', 'Answer the system prompt. Pick the same screen you are sharing.'), btn('Cancel', '', 'stop'));
  else if (c.granted) b.append(el('span', '', `${nameOf(c.granted)} is controlling this PC`), btn('Take back control', 'bad', 'stop'));
  document.title = c.asking ? 'Control request: UnderTalk' : c.granted ? 'BEING CONTROLLED: UnderTalk' : 'UnderTalk';
  marks();
}
function renderLog() {
  const L = $('log'), stick = L.scrollHeight - L.scrollTop - L.clientHeight < 60;
  const list = msgs.filter(m => m.channel === channel).slice(-500);
  L.replaceChildren(...(list.length ? list.map(m => {
    const d = el('div', m.pub === S?.me.pub ? 'msg mine' : 'msg'), b = el('b', '', m.name); b.title = 'Key ' + m.pub.slice(0, 12);
    d.append(b, el('time', '', new Date(m.ts).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })), el('div', '', m.text)); return d;
  }) : [el('div', 'empty', 'No messages in #' + channel + ' yet')]));
  if (stick) L.scrollTop = L.scrollHeight;
}
const marks = () => document.querySelectorAll('.person[data-slot]').forEach(d => { const v = talking[d.dataset.slot] || 0; d.classList.toggle('talk', v > .02); d.style.setProperty('--v', Math.min(1, Math.sqrt(v) * 1.3).toFixed(2)); });
setInterval(async () => {
  if (!S?.me.voice || !pc) return;
  for (const p of S.peers) if (p.slot >= 0 && slotRx[p.slot]) (await slotRx[p.slot].getStats()).forEach(r => { if (r.type === 'inbound-rtp') talking[p.slot] = r.audioLevel; });
  if (mic) (await pc.getStats(mic.getAudioTracks()[0])).forEach(r => { if (r.type === 'media-source') talking.me = S.me.muted ? 0 : r.audioLevel; });
  marks();
}, 120);

const joinLabel = () => { $('join').textContent = S?.status === 'joining' ? 'Joining…' : $('key').value ? 'Join' : 'Ask to join'; };
$('key').oninput = joinLabel;
$('cancelJoin').onclick = () => send({ t: 'cancelJoin' });
$('copyCode').onclick = async () => { try { await navigator.clipboard.writeText($('regCode').value); toast('Copied'); } catch { $('regCode').select(); } };
$('setup').onsubmit = e => { e.preventDefault(); send({ t: 'join', name: $('name').value, server: $('server').value, key: $('key').value }); $('key').value = ''; };
$('composer').onsubmit = e => { e.preventDefault(); if ($('text').value.trim()) send({ t: 'say', channel, text: $('text').value }); $('text').value = ''; };
$('mute').onclick = () => { const muted = !S.me.muted; mic?.getAudioTracks().forEach(t => t.enabled = !muted); send({ t: 'mute', muted }); };
$('cam').onclick = () => S.me.cam ? stopCam(true) : startCam();
$('share').onclick = () => S.me.share.on ? stopShare(true) : startShare();
connect();
