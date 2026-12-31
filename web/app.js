'use strict';
const $ = id => document.getElementById(id);
const store = {
  get(k, d) { try { return JSON.parse(localStorage.getItem(k)) ?? d; } catch { return d; } },
  set(k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch {} },
};
const canvas = $('screen'), ctx = canvas.getContext('2d', { alpha: false, desynchronized: true });
const inApp = navigator.userAgent.includes('PultApp');
const stage = $('stage'), view = $('view'), kbd = $('kbd');

// ---------- Соединение ----------
let ws = null, open = false, stopped = false, attempt = 0, timer = 0, lastPong = 0, epoch = 0;
let bytes = 0, level = 0, frames = 0, rateInfo = null, method = '', ping = 0, displayN = 0, displays = 1, noScreen = false;
let queue = Promise.resolve();

function send(o) {
  if (!open) return false;
  ws.send(JSON.stringify(o));
  return true;
}

function note(text, btn, fn) {
  const n = $('note');
  n.textContent = text;
  n.classList.toggle('big', !!btn);
  if (btn) {
    const b = document.createElement('button');
    b.textContent = btn; b.className = 'main';
    b.onclick = fn;
    n.append(b);
  }
}

function connect() {
  clearTimeout(timer);
  if (stopped || (ws && ws.readyState < 2)) return;
  const my = ++epoch;
  const s = ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/ws');
  s.binaryType = 'arraybuffer';
  const guard = setTimeout(() => lost(my), 10000);
  s.onopen = () => {
    clearTimeout(guard);
    if (my !== epoch) return;
    open = true; attempt = 0; lastPong = performance.now(); noScreen = false;
    note('');
    resetDecoder();
    if (store.get('compat', false)) send({ t: 'compat', d: true });
    send({ t: 'mode', mode: store.get('mode', 'auto') });
    if (displayN) send({ t: 'display', n: displayN });
    if (document.hidden) send({ t: 'pause', d: true });
    videoOK.then(v => my === epoch && send({ t: 'hello', h264: v && videoFails < 3 }));
  };
  s.onmessage = e => {
    if (my !== epoch) return;
    lastPong = performance.now();
    if (typeof e.data === 'string') return onMsg(JSON.parse(e.data));
    bytes += e.data.byteLength;
    if (new Uint8Array(e.data, 0, 1)[0] === 2) return video(e.data);
    queue = queue.then(() => my === epoch && draw(e.data)).catch(console.error);
  };
  s.onclose = e => { clearTimeout(guard); lost(my, e.code); };
}

function lost(my, code) {
  if (my !== epoch) return;
  epoch++;
  const s = ws;
  ws = null; open = false;
  try { s.close(); } catch {}
  failPending();
  if (stopped) return;
  if (code === 4001) {
    stopped = true;
    note('Управление перешло на другое устройство.', 'Вернуть сюда', () => { stopped = false; note('Подключаюсь…'); connect(); });
    return;
  }
  note('Связь пропала, переподключаюсь… Программы на компе продолжают работать.');
  timer = setTimeout(async () => {
    try { if ((await fetch('api/me', { signal: AbortSignal.timeout(6000) })).status === 401) return showLogin(); } catch {}
    connect();
  }, Math.min(500 * 2 ** attempt++, 8000));
}

setInterval(() => {
  if (!open) return;
  if (performance.now() - lastPong > 15000) return lost(epoch);
  send({ t: 'ping', n: Math.floor(performance.now()) });
  const f = Math.round((frames - lastFrames) / 4), mb = (bytes - lastBytes) * 8 / 4e6;
  lastFrames = frames; lastBytes = bytes;
  $('stat').textContent = [`задержка ${ping} мс`, rateInfo ? `${f} кадр/с` : `качество ${5 - level} из 5`, `${mb.toFixed(1)} Мбит/с`, `${canvas.width}×${canvas.height}`, rateInfo ? 'H.264' : 'JPEG', method, `всего ${(bytes / 1048576).toFixed(0)} МБ`].filter(Boolean).join(' · ');
}, 4000);

let lastFrames = 0, lastBytes = 0;
function retryNow() { attempt = 0; if (!open && !stopped && !$('app').hidden) { if (ws) lost(epoch); clearTimeout(timer); connect(); } }
addEventListener('online', retryNow);
document.addEventListener('visibilitychange', () => {
  send({ t: 'pause', d: document.hidden }); // в фоне трафик не тратится
  if (!document.hidden) { retryNow(); wakeLock(); }
});
async function wakeLock() { try { await navigator.wakeLock?.request('screen'); } catch {} }

function onMsg(m) {
  switch (m.t) {
    case 'pong': ping = Math.max(0, Math.round(performance.now() - m.n)); break;
    case 'level': level = m.n; rateInfo = null; break;
    case 'rate': rateInfo = m; break;
    case 'method': method = m.s; break;
    case 'displays': displays = m.n; displayN = m.i; $('mDisplay').hidden = m.n < 2; break;
    case 'noscreen': noScreen = true; note('Экран компа сейчас недоступен, жду…'); break;
    case 'cur':
      setShape(m.s);
      if (performance.now() - localMove > 400) { cur.x = m.x; cur.y = m.y; placeCursor(); }
      break;
    case 'pasted': case 'clip': settle(m); break;
  }
}

// ---------- Видео ----------
const videoOK = (async () => {
  try { return (await VideoDecoder.isConfigSupported({ codec: 'avc1.42E02A', codedWidth: 1920, codedHeight: 1080, optimizeForLatency: true })).supported; } catch { return false; }
})();
let dec = null, decKey = '', needKey = true, videoFails = 0;
function resetDecoder() { try { dec?.close(); } catch {} dec = null; decKey = ''; needKey = true; }
function decoderFailed(e) {
  console.warn('декодер', e);
  resetDecoder();
  if (++videoFails >= 3) send({ t: 'hello', h264: false }); // видео не идёт: просим картинки
  send({ t: 'keyframe' });
}
function setSize(w, h) { if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; layout(); } }
function clearNoScreen() { if (noScreen) { noScreen = false; note(''); } }

function video(buf) {
  const v = new DataView(buf), seq = v.getUint32(1), key = v.getUint8(5) === 1, w = v.getUint16(6), h = v.getUint16(8);
  const data = new Uint8Array(buf, 10);
  if (needKey && !key) return send({ t: 'ack', n: seq });
  if (key) {
    // Профиль и уровень берём из SPS (NAL 7), он идёт первым в ключевом кадре.
    let i = 0;
    while (i < 200 && !(data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 1 && (data[i + 3] & 31) === 7)) i++;
    const codec = 'avc1.' + [...data.subarray(i + 4, i + 7)].map(x => x.toString(16).padStart(2, '0')).join('');
    if (!dec || dec.state !== 'configured' || decKey !== codec + w + 'x' + h) {
      resetDecoder();
      const my = dec = new VideoDecoder({
        output(f) {
          if (my === dec) { setSize(w, h); ctx.drawImage(f, 0, 0, w, h); frames++; clearNoScreen(); }
          f.close();
        },
        error(e) { if (my === dec) decoderFailed(e); },
      });
      dec.configure({ codec, codedWidth: w, codedHeight: h, optimizeForLatency: true });
      decKey = codec + w + 'x' + h;
    }
    needKey = false;
  }
  try { dec.decode(new EncodedVideoChunk({ type: key ? 'key' : 'delta', timestamp: seq * 1000, data })); } catch (e) { return decoderFailed(e); }
  // Подтверждаем сразу; если декодер не успевает, комп притормозит.
  const d = dec, my = epoch, ack = () => my === epoch && send({ t: 'ack', n: seq });
  if (d.decodeQueueSize <= 4) return ack();
  const wait = () => { if (d.state !== 'configured' || d.decodeQueueSize <= 4) { d.removeEventListener('dequeue', wait); ack(); } };
  d.addEventListener('dequeue', wait);
}

async function draw(buf) {
  const v = new DataView(buf);
  const seq = v.getUint32(1), w = v.getUint16(5), h = v.getUint16(7), n = v.getUint16(9);
  let o = 11;
  const parts = [];
  for (let i = 0; i < n; i++) {
    const x = v.getUint16(o), y = v.getUint16(o + 2), len = v.getUint32(o + 8);
    parts.push(createImageBitmap(new Blob([new Uint8Array(buf, o + 12, len)], { type: 'image/jpeg' })).then(b => [b, x, y]));
    o += 12 + len;
  }
  const done = await Promise.all(parts);
  setSize(w, h);
  for (const [b, x, y] of done) { ctx.drawImage(b, x, y); b.close(); }
  frames++;
  clearNoScreen();
  send({ t: 'ack', n: seq });
}

// Запросы, на которые комп присылает ответ.
const pending = new Map();
function request(o) {
  return new Promise((res, rej) => {
    const id = Math.random().toString(36).slice(2);
    if (!send({ ...o, id })) return rej(new Error('нет связи'));
    const t = setTimeout(() => { pending.delete(id); rej(new Error('комп не ответил')); }, 15000);
    pending.set(id, m => { clearTimeout(t); m && m.ok ? res(m) : rej(new Error(m ? 'буфер обмена занят' : 'связь прервалась')); });
  });
}
function settle(m) { const f = pending.get(m.id); pending.delete(m.id); f?.(m); }
function failPending() { for (const f of pending.values()) f(null); pending.clear(); }

// ---------- Масштаб и курсор ----------
let zoom = 1, px = 0, py = 0, fit = 1, localMove = 0;
const cur = { x: .5, y: .5 };
let shape = 'default';
function setShape(s) {
  if (!s || s === shape) return;
  shape = s;
  stage.style.setProperty('--cursor', s); // на ноутбуке курсор рисует сама система, без задержки
  $('cursor').dataset.s = s;
}
function fillZoom() { return Math.max(stage.clientWidth / canvas.width, stage.clientHeight / canvas.height) / fit; }

function layout() {
  const W = stage.clientWidth, H = stage.clientHeight;
  fit = Math.min(W / canvas.width, H / canvas.height);
  const s = fit * zoom, w = canvas.width * s, h = canvas.height * s;
  px = w <= W ? (W - w) / 2 : Math.min(0, Math.max(W - w, px));
  py = h <= H ? (H - h) / 2 : Math.min(0, Math.max(H - h, py));
  view.style.transform = `translate(${px}px,${py}px) scale(${s})`;
  placeCursor();
}
function placeCursor() {
  const s = fit * zoom;
  $('cursor').style.transform = `translate(${px + cur.x * canvas.width * s}px,${py + cur.y * canvas.height * s}px)`;
}
function zoomAt(cx, cy, k) {
  const z = Math.min(8, Math.max(1, zoom * k)), r = z / zoom;
  px = cx - (cx - px) * r; py = cy - (cy - py) * r; zoom = z;
  layout();
}
function follow() { // держать курсор в кадре при увеличении
  const s = fit * zoom, W = stage.clientWidth, H = stage.clientHeight, m = Math.min(W, H) * .2;
  const x = px + cur.x * canvas.width * s, y = py + cur.y * canvas.height * s;
  if (x < m) px += m - x; else if (x > W - m) px -= x - (W - m);
  if (y < m) py += m - y; else if (y > H - m) py -= y - (H - m);
  layout();
}
new ResizeObserver(() => { layout(); if (zoom > 1) follow(); }).observe(stage);

let moveQueued = false;
function flushMove() { if (moveQueued) { moveQueued = false; send({ t: 'move', x: cur.x, y: cur.y }); } }
function moveTo(x, y) {
  cur.x = Math.min(1, Math.max(0, x)); cur.y = Math.min(1, Math.max(0, y));
  localMove = performance.now();
  placeCursor();
  if (!moveQueued) { moveQueued = true; setTimeout(flushMove, 25); }
}
function toRemote(e) {
  const r = stage.getBoundingClientRect(), s = fit * zoom;
  return [(e.clientX - r.left - px) / (canvas.width * s), (e.clientY - r.top - py) / (canvas.height * s)];
}
function button(b, d) { flushMove(); send({ t: 'btn', b, d }); }
function click(b) { button(b, true); button(b, false); }

// ---------- Пальцы ----------
const pts = new Map();
let g = null; // текущий жест
const dist = (a, b) => Math.hypot(a.x - b.x, a.y - b.y);

stage.addEventListener('pointerdown', e => {
  if (e.target.closest('#note')) return;
  e.preventDefault();
  closeDock();
  if (e.pointerType === 'mouse') {
    stage.classList.add('mouse');
    stage.setPointerCapture(e.pointerId);
    if (!phone) kbd.focus({ preventScroll: true });
    moveTo(...toRemote(e));
    if (e.button <= 2) button(e.button, true);
    return;
  }
  stage.classList.remove('mouse');
  stage.setPointerCapture(e.pointerId);
  pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (pts.size === 1) {
    const my = g = { x: e.clientX, y: e.clientY, moved: false, held: false, drag: false, multi: false };
    g.timer = setTimeout(() => {
      if (g !== my || my.moved || my.multi) return;
      my.held = true;
      navigator.vibrate?.(15);
    }, 450);
    if (touchMode() === 'tap') g.start = toRemote(e);
  } else if (pts.size === 2 && g) {
    clearTimeout(g.timer);
    if (g.drag) { button(0, false); g.drag = false; }
    const [a, b] = [...pts.values()];
    g.multi = true; g.kind = null;
    g.d0 = g.d = dist(a, b); g.cx = g.cx0 = (a.x + b.x) / 2; g.cy = g.cy0 = (a.y + b.y) / 2; g.acc = 0; g.accx = 0;
  }
});

stage.addEventListener('pointermove', e => {
  if (e.pointerType === 'mouse') { stage.classList.add('mouse'); return moveTo(...toRemote(e)); }
  const p = pts.get(e.pointerId);
  if (!p || !g) return;
  const dx = e.clientX - p.x, dy = e.clientY - p.y;
  p.x = e.clientX; p.y = e.clientY;
  if (g.multi) return twoFingers();
  if (!g.moved) {
    if (Math.hypot(p.x - g.x, p.y - g.y) < 8) return;
    g.moved = true;
    clearTimeout(g.timer);
    if (g.held) {
      if (g.start) moveTo(...g.start);
      g.drag = true;
      button(0, true);
    }
  }
  if (touchMode() === 'pad') {
    const s = fit * zoom, k = 1 + Math.min(1.5, Math.hypot(dx, dy) / 14); // быстрее палец, дальше курсор
    moveTo(cur.x + dx * k / (canvas.width * s), cur.y + dy * k / (canvas.height * s));
    if (zoom > 1) follow();
  } else if (g.drag) moveTo(...toRemote(e));
  else { px += dx; py += dy; layout(); }
});

function twoFingers() {
  if (pts.size < 2) return;
  const [a, b] = [...pts.values()], d = dist(a, b), cx = (a.x + b.x) / 2, cy = (a.y + b.y) / 2;
  if (!g.kind) {
    if (Math.abs(d - g.d0) > 28) g.kind = 'zoom';
    else if (Math.hypot(cx - g.cx0, cy - g.cy0) > 12) g.kind = 'scroll';
    else return;
    g.moved = true;
  }
  if (g.kind === 'zoom') {
    const r = stage.getBoundingClientRect();
    px += cx - g.cx; py += cy - g.cy;
    zoomAt(cx - r.left, cy - r.top, d / g.d);
  } else {
    g.acc += (cy - g.cy) * 4; g.accx -= (cx - g.cx) * 4;
    const y = Math.trunc(g.acc / 30) * 30, x = Math.trunc(g.accx / 30) * 30;
    if (x || y) { g.acc -= y; g.accx -= x; send({ t: 'wheel', dx: x, dy: y }); }
  }
  g.d = d; g.cx = cx; g.cy = cy;
}

function up(e) {
  if (e.pointerType === 'mouse') { if (e.type === 'pointerup' && e.button <= 2) { moveTo(...toRemote(e)); button(e.button, false); } return; }
  if (!pts.delete(e.pointerId) || !g || pts.size) return;
  clearTimeout(g.timer);
  if (g.drag) button(0, false);
  else if (e.type === 'pointerup' && !g.moved) {
    if (g.start && !g.multi) moveTo(...g.start);
    click(g.multi || g.held ? 2 : 0);
  }
  g = null;
}
stage.addEventListener('pointerup', up);
stage.addEventListener('pointercancel', up);
stage.addEventListener('contextmenu', e => e.preventDefault());
stage.addEventListener('wheel', e => {
  e.preventDefault();
  const k = e.deltaMode === 1 ? 40 : 1.2;
  send({ t: 'wheel', dx: Math.round(e.deltaX * k), dy: Math.round(-e.deltaY * k) });
}, { passive: false });

const touchMode = () => store.get('touch', 'pad');
const phone = matchMedia('(pointer:coarse)').matches;

// ---------- Клавиатура ----------
const MODS = ['ctrl', 'alt', 'shift', 'win'], sticky = new Set();
const RU = 'йцукенгшщзхъфывапролджэячсмитьбю', EN = "qwertyuiop[]asdfghjkl;'zxcvbnm,.";
const toKey = c => { c = c.toLowerCase(); const i = RU.indexOf(c); return i >= 0 ? EN[i] : c === ' ' ? 'space' : c; };

for (const [label, k] of [['Esc', 'esc'], ['Tab', 'tab'], ['Ctrl', 'ctrl'], ['Alt', 'alt'], ['Shift', 'shift'], ['Win', 'win'], ['Enter', 'enter'],
  ['Копир.', 'ctrl+c'], ['Встав.', 'ctrl+v'], ['Отмена', 'ctrl+z'], ['Всё', 'ctrl+a'], ['Сохр.', 'ctrl+s'], ['Alt+Tab', 'alt+tab'], ['Язык', 'win+space'],
  ['←', 'left'], ['↑', 'up'], ['↓', 'down'], ['→', 'right'], ['Стереть', 'backspace'], ['Del', 'delete'], ['Home', 'home'], ['End', 'end'], ['PgUp', 'pageup'], ['PgDn', 'pagedown']]) {
  const b = document.createElement('button');
  b.textContent = label; b.dataset.k = k;
  b.addEventListener('pointerdown', e => e.preventDefault()); // не закрывать клавиатуру телефона
  b.onclick = () => {
    if (MODS.includes(k)) { sticky.has(k) ? sticky.delete(k) : sticky.add(k); showSticky(); } else combo(k);
  };
  $('keys').append(b);
}
function showSticky() { for (const b of $('keys').children) if (MODS.includes(b.dataset.k)) { const on = sticky.has(b.dataset.k); b.classList.toggle('on', on); b.setAttribute('aria-pressed', on); } }
function combo(k) {
  const parts = k.split('+');
  send({ t: 'combo', s: [...[...sticky].filter(m => !parts.includes(m)), ...parts].join('+') });
  sticky.clear(); showSticky();
}
function typeText(s) {
  if (!s) return;
  if (sticky.size) { combo(toKey(s[0])); s = s.slice(1); }
  if (s) send({ t: 'text', s });
}

// Клавиатура Android не сообщает нажатия, поэтому сравниваем текст поля.
const PAD = '\u200b'.repeat(8);
let was = PAD;
function resetKbd() { kbd.value = was = PAD; kbd.setSelectionRange(PAD.length, PAD.length); }
kbd.addEventListener('focus', () => { resetKbd(); if (phone) $('keys').hidden = false; });
kbd.addEventListener('blur', () => { $('keys').hidden = true; });
kbd.addEventListener('input', e => {
  const now = kbd.value;
  let i = 0;
  while (i < was.length && i < now.length && was[i] === now[i]) i++;
  if (i && /[\ud800-\udbff]/.test(was[i - 1])) i--; // не разрезать эмодзи
  for (let n = [...was.slice(i)].length; n > 0; n--) send({ t: 'combo', s: 'backspace' });
  typeText(now.slice(i).replaceAll('\u200b', ''));
  was = now;
  if (!e.isComposing && (now.length > 200 || now.length < PAD.length || now.endsWith('\n'))) resetKbd();
});
kbd.addEventListener('compositionend', () => setTimeout(() => { if (kbd.value.length > 200 || kbd.value.length < PAD.length) resetKbd(); }));

const CODES = { Escape: 'esc', Tab: 'tab', Enter: 'enter', NumpadEnter: 'enter', Backspace: 'backspace', Delete: 'delete', Insert: 'insert', Home: 'home', End: 'end',
  PageUp: 'pageup', PageDown: 'pagedown', ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down', Space: 'space', CapsLock: 'capslock', PrintScreen: 'printscreen',
  ControlLeft: 'ctrl', ControlRight: 'ctrl', AltLeft: 'alt', AltRight: 'alt', ShiftLeft: 'shift', ShiftRight: 'shift', MetaLeft: 'win', MetaRight: 'win', ContextMenu: 'menu',
  Semicolon: ';', Equal: '=', Comma: ',', Minus: '-', Period: '.', Slash: '/', Backquote: '`', BracketLeft: '[', Backslash: '\\', BracketRight: ']', Quote: "'" };
const codeKey = c => CODES[c] || (/^Key[A-Z]$/.test(c) ? c[3].toLowerCase() : /^Digit\d$/.test(c) ? c[5] : /^F\d+$/.test(c) ? c.toLowerCase() : null);
const down = new Set();
const typing = e => e.target !== kbd && e.target.closest?.('input,textarea,select,.sheet,#login');

addEventListener('keydown', e => {
  if ($('app').hidden || typing(e) || e.isComposing || e.key === 'Unidentified' || e.key === 'Process') return;
  const k = codeKey(e.code);
  if (!k) return; // экранная клавиатура: сработает событие input
  if (e.getModifierState('AltGraph') && e.key.length === 1) { e.preventDefault(); return send({ t: 'text', s: e.key }); }
  const cmd = e.ctrlKey || e.altKey || e.metaKey;
  if (e.ctrlKey && !e.altKey && !e.shiftKey && k === 'v') return; // придёт событие paste с текстом ноутбука
  e.preventDefault();
  if (e.ctrlKey && !e.altKey && !e.shiftKey && k === 'c' && !e.repeat) {
    return void request({ t: 'copy', d: true }).then(m => m.s && navigator.clipboard?.writeText(m.s)).catch(() => {});
  }
  if (e.key.length === 1 && !cmd) { typeText(e.key); return; }
  if (sticky.size && !MODS.includes(k)) return combo(k);
  down.add(k);
  send({ t: 'key', s: k, d: true });
});
addEventListener('keyup', e => {
  const k = codeKey(e.code);
  if (k && down.delete(k)) { e.preventDefault(); send({ t: 'key', s: k, d: false }); }
});
addEventListener('blur', () => { for (const k of down) send({ t: 'key', s: k, d: false }); down.clear(); });
addEventListener('paste', e => {
  if ($('app').hidden || typing(e)) return;
  e.preventDefault();
  const s = e.clipboardData.getData('text/plain');
  if (s) request({ t: 'paste', s }).catch(err => flash(err.message));
  else send({ t: 'combo', s: 'ctrl+v' });
});
function flash(t) { note(t); setTimeout(() => { if (open && !noScreen) note(''); }, 2500); }

$('bKbd').addEventListener('pointerdown', e => e.preventDefault());
$('bKeys').onclick = () => { closeDock(); $('keys').hidden = !$('keys').hidden; };
$('bKbd').onclick = () => {
  closeSheets(); closeDock();
  if (document.activeElement === kbd) kbd.blur(); else kbd.focus({ preventScroll: true });
};

// ---------- Панели ----------
const sheets = { bPrompt: 'sPrompt', bQuick: 'sQuick', bFiles: 'sFiles', bPcs: 'sPcs', bMore: 'sMore' };
function closeSheets() {
  for (const s of Object.values(sheets)) $(s).hidden = true;
  $('shade').hidden = true;
}
$('shade').onclick = closeSheets;
for (const [b, s] of Object.entries(sheets)) $(b).onclick = () => {
  closeSheets(); closeDock();
  $(s).hidden = $('shade').hidden = false;
  if (b === 'bPcs') loadPcs();
  if (b === 'bPrompt') { history_(); $('prompt').focus(); }
  if (b === 'bQuick') loadQuick();
  if (b === 'bFiles') loadFiles();
};
document.querySelectorAll('[data-close]').forEach(b => b.onclick = closeSheets);

async function api(path, opt = {}) {
  let r;
  try { r = await fetch('api/' + path, opt); } catch { throw new Error('нет связи с компом'); }
  if (r.status === 401 && path !== 'login') { showLogin(); throw new Error('нужно войти заново'); }
  if (!r.ok) throw new Error((await r.text()).trim() || 'ошибка ' + r.status);
  return r;
}

// Промпт: текст стирается только после подтверждения от компа.
const prompt_ = $('prompt');
prompt_.value = store.get('draft', '');
prompt_.oninput = () => store.set('draft', prompt_.value);
async function sendPrompt(enter) {
  const s = prompt_.value;
  if (!s.trim()) return;
  $('pMsg').textContent = 'Отправляю…';
  $('pSend').disabled = $('pPaste').disabled = true;
  try {
    await request({ t: 'paste', s, d: enter });
    store.set('hist', [s, ...store.get('hist', []).filter(x => x !== s)].slice(0, 20));
    if (prompt_.value === s) { prompt_.value = ''; store.set('draft', ''); }
    $('pMsg').textContent = '';
    closeSheets();
  } catch (e) { $('pMsg').textContent = `Не подтверждено: ${e.message}. Текст сохранён; проверьте на экране, не вставился ли он.`; }
  $('pSend').disabled = $('pPaste').disabled = false;
}
$('pSend').onclick = () => sendPrompt(true);
$('pPaste').onclick = () => sendPrompt(false);
$('pClear').onclick = () => { prompt_.value = ''; store.set('draft', ''); $('pMsg').textContent = ''; };
$('pCopy').onclick = async () => {
  try {
    const m = await request({ t: 'copy', d: true });
    if (!m.s) return void ($('pMsg').textContent = 'На компе не скопирован текст.');
    let ok = false;
    try { await navigator.clipboard.writeText(m.s); ok = true; } catch {}
    if (!ok) { prompt_.value += m.s; store.set('draft', prompt_.value); }
    $('pMsg').textContent = ok ? 'Скопировано в буфер телефона.' : 'Текст добавлен в поле.';
  } catch (e) { $('pMsg').textContent = 'Не получилось: ' + e.message; }
};
function history_() {
  $('hist').replaceChildren(...store.get('hist', []).map(s => {
    const b = document.createElement('button');
    b.textContent = s;
    b.onclick = () => { prompt_.value = s; store.set('draft', s); prompt_.focus(); };
    return b;
  }));
}

// Плавающая кнопка: перетаскивается, открывает панель.
const fab = $('fab');
let fabAt = store.get('fab', { x: 1, y: .62 }), fabMove = null;
function placeFab() {
  const W = stage.clientWidth - 64, H = stage.clientHeight - 64;
  fab.style.transform = `translate(${8 + fabAt.x * W}px,${8 + fabAt.y * H}px)`;
}
new ResizeObserver(placeFab).observe(stage);
fab.addEventListener('pointerdown', e => { e.preventDefault(); fab.setPointerCapture(e.pointerId); fabMove = { x: e.clientX, y: e.clientY, moved: false }; });
fab.addEventListener('pointermove', e => {
  if (!fabMove || (!fabMove.moved && Math.hypot(e.clientX - fabMove.x, e.clientY - fabMove.y) < 8)) return;
  fabMove.moved = true;
  const r = stage.getBoundingClientRect();
  fabAt = { x: Math.min(1, Math.max(0, (e.clientX - r.left - 32) / (r.width - 64))), y: Math.min(1, Math.max(0, (e.clientY - r.top - 32) / (r.height - 64))) };
  placeFab();
});
fab.addEventListener('pointerup', () => {
  if (!fabMove) return;
  const m = fabMove.moved;
  fabMove = null;
  if (!m) return toggleDock();
  fabAt.x = fabAt.x < .5 ? 0 : 1; // прилипает к краю
  store.set('fab', fabAt);
  placeFab();
});
fab.addEventListener('pointercancel', () => { fabMove = null; });
fab.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); e.stopPropagation(); toggleDock(); } });
function toggleDock() { $('dock').hidden = !$('dock').hidden; fab.setAttribute('aria-expanded', !$('dock').hidden); }
function closeDock() { $('dock').hidden = true; fab.setAttribute('aria-expanded', false); }
$('bFit').onclick = () => { closeDock(); const f = fillZoom(); zoom = zoom > 1.01 ? 1 : f > 1.05 ? f : 2; layout(); if (zoom > 1) follow(); };
// Системная кнопка «назад» в приложении.
window.pultBack = () => {
  if (!$('shade').hidden) return closeSheets(), true;
  if (!$('dock').hidden) return closeDock(), true;
  return false;
};

async function loadPcs() {
  $('pcMsg').textContent = 'Ищу компьютеры в вашей сети…';
  try {
    const l = await (await api('peers')).json();
    $('pcMsg').textContent = l.length ? '' : 'Список недоступен: на этом компе не отвечает Tailscale.';
    $('pcList').replaceChildren(...l.map(p => {
      const b = document.createElement('button'), n = document.createElement('b'), s = document.createElement('span');
      n.textContent = p.name;
      s.textContent = p.self ? 'Вы здесь' : !p.online ? 'Не в сети' : p.pult ? 'Подключиться' : 'Пульт не установлен';
      b.className = p.pult && p.online ? 'live' : '';
      b.disabled = p.self || !p.pult || !p.online;
      b.onclick = () => { location.href = p.url; };
      b.append(n, s);
      return b;
    }));
  } catch (e) { $('pcMsg').textContent = e.message; }
}

let quick = [];
async function loadQuick() {
  try { quick = await (await api('buttons')).json(); $('qMsg').textContent = ''; } catch (e) { $('qMsg').textContent = e.message; }
  drawQuick();
}
function drawQuick() {
  $('quick').replaceChildren(...quick.map(q => {
    const b = document.createElement('button');
    b.textContent = q.label;
    b.onclick = () => { q.run ? send({ t: 'run', s: q.run }) : send({ t: 'combo', s: q.keys }); closeSheets(); };
    return b;
  }));
  $('quickEdit').replaceChildren(...quick.map((q, i) => {
    const d = document.createElement('div'), s = document.createElement('span'), b = document.createElement('button');
    s.textContent = `${q.label}: ${q.run || q.keys}`;
    b.textContent = 'Убрать';
    b.onclick = () => saveQuick(quick.filter((_, j) => j !== i));
    d.append(s, b);
    return d;
  }));
}
async function saveQuick(list) {
  try { await api('buttons', { method: 'PUT', body: JSON.stringify(list) }); quick = list; $('qMsg').textContent = ''; drawQuick(); return true; } catch (e) { $('qMsg').textContent = e.message; }
}
$('quickAdd').kind.onchange = e => $('quickAdd').val.placeholder = e.target.value === 'run' ? 'notepad или путь к программе' : 'ctrl+shift+t';
$('quickAdd').onsubmit = async e => {
  e.preventDefault();
  const f = e.target;
  if (await saveQuick([...quick, { label: f.label.value.trim(), [f.kind.value]: f.val.value.trim() }])) { f.label.value = f.val.value = ''; }
};

const size = n => n < 1024 ? n + ' Б' : n < 1048576 ? (n / 1024).toFixed(0) + ' КБ' : (n / 1048576).toFixed(1) + ' МБ';
async function loadFiles() {
  try {
    const r = await (await api('files')).json();
    $('fDir').textContent = 'Папка на компе: ' + r.dir;
    $('fList').replaceChildren(...r.files.map(f => {
      const li = document.createElement('li'), a = document.createElement('a'), n = document.createElement('span'), s = document.createElement('span');
      a.href = 'api/files/' + encodeURIComponent(f.name); a.download = f.name;
      n.textContent = f.name; s.textContent = size(f.size);
      a.append(n, s); li.append(a);
      return li;
    }));
  } catch (e) { $('fMsg').textContent = e.message; }
}
function upload(f) {
  return new Promise((res, rej) => {
    const x = new XMLHttpRequest();
    x.open('POST', 'api/files/' + encodeURIComponent(f.name.replace(/[\\/:*?"<>|]/g, '_')));
    x.upload.onprogress = e => $('fMsg').textContent = `${f.name}: ${Math.round(e.loaded / e.total * 100)}%`;
    x.onload = () => x.status === 200 ? res() : rej(new Error(x.responseText.trim()));
    x.onerror = () => rej(new Error('связь прервалась, отправьте ещё раз'));
    x.send(f);
  });
}
$('up').onchange = async e => {
  let n = 0;
  try { for (const f of e.target.files) { await upload(f); n++; } $('fMsg').textContent = `Отправлено файлов: ${n}`; } catch (err) { $('fMsg').textContent = err.message; }
  e.target.value = '';
  loadFiles();
};

for (const [name, def] of [['touch', 'pad'], ['mode', 'auto']]) for (const r of document.getElementsByName(name)) {
  r.checked = r.value === store.get(name, def);
  r.onchange = () => { store.set(name, r.value); if (name === 'mode') send({ t: 'mode', mode: r.value }); };
}
$('mDisplay').onclick = () => { displayN = (displayN + 1) % displays; send({ t: 'display', n: displayN }); closeSheets(); };
$('mCompat').checked = store.get('compat', false);
$('mCompat').onchange = e => { store.set('compat', e.target.checked); send({ t: 'compat', d: e.target.checked }); };
$('mFull').hidden = inApp;
$('mFull').onclick = async () => {
  closeSheets();
  if (document.fullscreenElement) return document.exitFullscreen();
  try { await document.documentElement.requestFullscreen(); await navigator.keyboard?.lock?.(); } catch {}
};
$('mCad').onclick = () => { send({ t: 'cad' }); closeSheets(); };
$('mLock').onclick = () => { send({ t: 'lock' }); closeSheets(); };
$('mOut').onclick = async () => { try { await api('logout', { method: 'POST' }); showLogin(); } catch (e) { flash(e.message); closeSheets(); } };

// ---------- Вход ----------
function showLogin() {
  stopped = true;
  if (ws) lost(epoch);
  clearTimeout(timer);
  $('app').hidden = true; $('login').hidden = false; $('pass').focus();
}
function start() {
  stopped = false;
  $('login').hidden = true; $('app').hidden = false;
  closeSheets(); layout(); note('Подключаюсь…'); connect(); wakeLock();
}
$('login').onsubmit = async e => {
  e.preventDefault();
  $('loginErr').textContent = '';
  try {
    await api('login', { method: 'POST', body: JSON.stringify({ password: $('pass').value }) });
    $('pass').value = '';
    start();
  } catch (err) { $('loginErr').textContent = err.message; }
};
if (!inApp) navigator.serviceWorker?.register('sw.js').catch(() => {});
const android = /Android/.test(navigator.userAgent) && !inApp;
document.querySelectorAll('.getapp').forEach(x => x.hidden = !android);
document.querySelectorAll('.openapp').forEach(x => x.href = 'pult://open?host=' + encodeURIComponent(location.host));
if (phone) $('bKeys').hidden = true;
fetch('api/me').then(r => r.status === 401 ? showLogin() : start(), start);
