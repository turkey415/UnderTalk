'use strict';
const $ = id => document.getElementById(id);
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
let ws, S = null, channel = 'general', msgs = [], pc, micTx, screenTx, stream = null, mic = null, watching = '', bitrate = 0, lastSlow = 0;
const slotRx = {}, audioEls = {}, vols = {}, talking = {};

const send = m => ws?.readyState === 1 && ws.send(JSON.stringify(m));
let toastT;
function toast(t) { $('toast').textContent = t; $('toast').classList.add('on'); clearTimeout(toastT); toastT = setTimeout(() => $('toast').classList.remove('on'), 4500); }

function connect() {
  ws = new WebSocket(`ws://${location.host}/ws`);
  ws.onopen = () => { msgs = []; startPC(); };
  ws.onclose = e => {
    stopShare(false); stopMic(); closeStage(false);
    if (e.code === 4000) { document.body.textContent = 'UnderTalk is open in another window. Reload to use it here.'; return; }
    setTimeout(connect, 1500);
  };
  ws.onmessage = async e => {
    const m = JSON.parse(e.data);
    if (m.t === 'state') { S = m; render(); }
    else if (m.t === 'msgs') { msgs.push(...m.msgs); msgs.sort((a, b) => a.ts - b.ts); renderLog(); }
    else if (m.t === 'answer') await pc.setRemoteDescription({ type: 'answer', sdp: m.sdp });
    else if (m.t === 'error' || m.t === 'notice') toast(m.text);
    else if (m.t === 'watchEnded' && m.peer === watching) { closeStage(false); toast('The screen share ended'); }
    else if (m.t === 'slow') slower();
  };
}

// ---------- media: one connection, to UnderTalk on this PC ----------
async function startPC() {
  pc?.close();
  const p = pc = new RTCPeerConnection();
  micTx = p.addTransceiver('audio', { direction: 'sendonly' });
  for (let i = 0; i < 8; i++) p.addTransceiver('audio', { direction: 'recvonly' });
  screenTx = p.addTransceiver('video', { direction: 'sendonly' });
  p.addTransceiver('video', { direction: 'recvonly' });
  p.ontrack = e => {
    const id = e.streams[0].id;
    if (id === 'screen') { try { e.receiver.jitterBufferTarget = 0; } catch { } $('video').srcObject = e.streams[0]; return; }
    const n = +id.slice(4);
    slotRx[n] = e.receiver;
    audioEls[n]?.remove();
    const a = audioEls[n] = el('audio'); a.autoplay = true; a.srcObject = e.streams[0]; $('audios').append(a);
  };
  p.onconnectionstatechange = () => { if (p === pc && p.connectionState === 'failed') { toast('Audio/video link restarted'); startPC().then(reattach); } };
  await p.setLocalDescription(await p.createOffer());
  send({ t: 'offer', sdp: p.localDescription.sdp });
}
async function reattach() {
  if (mic) await micTx.sender.replaceTrack(mic.getAudioTracks()[0]);
  if (stream) { await screenTx.sender.replaceTrack(stream.getVideoTracks()[0]); await setRate(bitrate); }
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
  stream = s;
  const track = s.getVideoTracks()[0];
  track.contentHint = fps > 30 ? 'motion' : 'detail';
  track.onended = () => stopShare(true);
  await screenTx.sender.replaceTrack(track);
  const t = track.getSettings(); // the real size; scaling happens in the encoder
  bitrate = mbps * 1e6;
  await setRate(bitrate, Math.max(1, (t.width || width) / width));
  send({ t: 'share', share: { on: true, w: t.width || 0, h: t.height || 0, monitor: t.displaySurface === 'monitor' } });
}
function stopShare(tell) {
  if (!stream) return;
  stream.getTracks().forEach(t => { t.onended = null; t.stop(); }); stream = null;
  screenTx.sender.replaceTrack(null).catch(() => { });
  if (tell) send({ t: 'share', share: { on: false } });
}
let curRate = 0, curScale = 1;
async function setRate(bps, scale = curScale) {
  curRate = bps; curScale = scale;
  const p = screenTx.sender.getParameters();
  if (!p.encodings?.length) return;
  p.encodings[0].maxBitrate = Math.round(bps); p.encodings[0].scaleResolutionDownBy = scale;
  await screenTx.sender.setParameters(p).catch(e => console.warn(e));
}
// A viewer fell behind: back off now, then climb again slowly.
function slower() {
  const now = Date.now();
  if (!stream || now - lastSlow < 2000) return;
  lastSlow = now; setRate(Math.max(curRate * .6, 4e5));
}
setInterval(() => { if (stream && curRate < bitrate && Date.now() - lastSlow > 8000) setRate(Math.min(curRate * 1.15, bitrate)); }, 4000);

// ---------- watching and controlling ----------
function watch(ip) { if (watching) closeStage(true); watching = ip; send({ t: 'watch', peer: ip }); render(); $('video').play().catch(() => { }); }
function closeStage(tell) {
  if (!watching) return;
  watching = ''; if (tell) send({ t: 'watch', peer: '' });
  if (document.fullscreenElement) document.exitFullscreen();
  if (S) render();
}
const active = () => S && S.control.remoteState === 'active' && S.control.remote === watching;
const input = i => send({ t: 'input', input: i });
const V = $('video');
function pos(e) {
  const r = V.getBoundingClientRect(), k = Math.min(r.width / V.videoWidth, r.height / V.videoHeight);
  const w = V.videoWidth * k, h = V.videoHeight * k;
  const x = (e.clientX - r.left - (r.width - w) / 2) / w, y = (e.clientY - r.top - (r.height - h) / 2) / h;
  return { x: Math.min(Math.max(x, 0), 1), y: Math.min(Math.max(y, 0), 1), inside: x >= 0 && x <= 1 && y >= 0 && y <= 1 };
}
const downKeys = new Set(), downBtns = new Set();
let moveEv = null, lastPos = { x: .5, y: .5 };
function flushMove() { if (!moveEv) return; lastPos = pos(moveEv); moveEv = null; if (active()) input({ k: 'move', x: lastPos.x, y: lastPos.y }); }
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
V.addEventListener('pointerdown', e => { if (!active()) return; e.preventDefault(); V.focus(); V.setPointerCapture(e.pointerId); buttons(e); });
V.addEventListener('pointerup', e => { if (active()) buttons(e); });
V.addEventListener('pointercancel', () => releaseAll());
V.addEventListener('pointermove', e => { if (!active()) return; buttons(e); if (!moveEv) requestAnimationFrame(flushMove); moveEv = e; });
V.addEventListener('contextmenu', e => { if (active()) e.preventDefault(); });
let wx = 0, wy = 0;
V.addEventListener('wheel', e => {
  if (!active()) return; e.preventDefault();
  const u = e.deltaMode === 1 ? 3 : e.deltaMode === 2 ? 1 : 100;
  wx += e.deltaX / u; wy += e.deltaY / u;
  const dx = Math.trunc(wx), dy = Math.trunc(wy); wx -= dx; wy -= dy;
  if (dx || dy) input({ k: 'wheel', dx, dy });
}, { passive: false });
V.addEventListener('keydown', e => { if (!active()) return; e.preventDefault(); downKeys.add(e.code); input({ k: 'key', code: e.code, down: true }); });
V.addEventListener('keyup', e => { if (downKeys.delete(e.code)) { e.preventDefault(); input({ k: 'key', code: e.code, down: false }); } });
function releaseAll() {
  for (const c of downKeys) input({ k: 'key', code: c, down: false });
  for (const b of downBtns) input({ k: 'up', b, x: lastPos.x, y: lastPos.y });
  downKeys.clear(); downBtns.clear();
}
V.addEventListener('blur', releaseAll); addEventListener('blur', releaseAll);

$('control').onclick = () => { if (S.control.remoteState) { releaseAll(); send({ t: 'ctl', do: 'release' }); } else send({ t: 'ctl', do: 'request', peer: watching }); };
$('unwatch').onclick = () => closeStage(true);
$('full').onclick = async () => {
  if (document.fullscreenElement) return document.exitFullscreen();
  await $('stage').requestFullscreen(); navigator.keyboard?.lock?.().catch(() => { }); V.focus();
};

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
    if (!voice && p.share?.on && p.ip) { const b = el('button', '', watching === p.ip ? 'Watching' : 'Watch'); b.disabled = watching === p.ip; b.onclick = () => watch(p.ip); d.append(b); }
    return d;
  };
  $('rooms').replaceChildren(...S.rooms.flatMap(r => {
    const on = S.me.voice === r, b = el('button', 'room', on ? r + ' (leave)' : r); b.setAttribute('aria-current', on); b.onclick = () => joinRoom(on ? '' : r);
    return [b, ...(on ? [person(S.me, true)] : []), ...S.peers.filter(p => p.voice === r).map(p => person(p, true))];
  }));
  $('people').replaceChildren(...(S.peers.length ? S.peers.map(p => person(p)) : [el('div', 'person empty', 'Nobody else yet')]));
  $('mute').setAttribute('aria-pressed', S.me.muted); $('mute').textContent = S.me.muted ? 'Muted' : 'Mute';
  $('share').textContent = S.me.share.on ? `Stop sharing (${S.viewers.length})` : 'Share screen'; $('share').setAttribute('aria-pressed', S.me.share.on);
  $('quality').disabled = S.me.share.on;

  $('stage').hidden = !watching;
  if (watching) {
    const p = S.peers.find(p => p.ip === watching), st = S.control.remoteState;
    $('stageName').textContent = nameOf(watching) + (st === 'active' ? "'s screen: you have control" : "'s screen");
    $('control').hidden = !p?.share.monitor;
    $('control').textContent = st === 'active' ? 'Give back control' : st === 'asked' ? 'Cancel request' : 'Request control';
    $('stage').classList.toggle('active', active());
  }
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
$('share').onclick = () => S.me.share.on ? stopShare(true) : startShare();
connect();
