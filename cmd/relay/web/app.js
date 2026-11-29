import { Channel, parseAgentHello, deriveKey, viewerHello, normalizePassword, KIND_JSON, KIND_FRAME } from "./crypto.js";

const $ = (id) => document.getElementById(id);
const dec = new TextDecoder();
const hex = (b) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
const unhex = (s) => new Uint8Array(s.match(/../g).map((h) => parseInt(h, 16)));

// ---------- Windows virtual-key codes by KeyboardEvent.code ----------
const VK = {
  Backspace: 8, Tab: 9, Enter: 13, ShiftLeft: 0xA0, ShiftRight: 0xA1, ControlLeft: 0xA2, ControlRight: 0xA3,
  AltLeft: 0xA4, AltRight: 0xA5, Pause: 0x13, CapsLock: 0x14, Escape: 0x1B, Space: 0x20,
  PageUp: 0x21, PageDown: 0x22, End: 0x23, Home: 0x24, ArrowLeft: 0x25, ArrowUp: 0x26, ArrowRight: 0x27, ArrowDown: 0x28,
  PrintScreen: 0x2C, Insert: 0x2D, Delete: 0x2E, MetaLeft: 0x5B, MetaRight: 0x5C, OSLeft: 0x5B, OSRight: 0x5C, ContextMenu: 0x5D,
  NumpadMultiply: 0x6A, NumpadAdd: 0x6B, NumpadSubtract: 0x6D, NumpadDecimal: 0x6E, NumpadDivide: 0x6F, NumpadEnter: 13,
  NumLock: 0x90, ScrollLock: 0x91,
  Semicolon: 0xBA, Equal: 0xBB, Comma: 0xBC, Minus: 0xBD, Period: 0xBE, Slash: 0xBF, Backquote: 0xC0,
  BracketLeft: 0xDB, Backslash: 0xDC, BracketRight: 0xDD, Quote: 0xDE, IntlBackslash: 0xE2,
};
for (let i = 0; i < 26; i++) VK["Key" + String.fromCharCode(65 + i)] = 65 + i;
for (let i = 0; i < 10; i++) { VK["Digit" + i] = 48 + i; VK["Numpad" + i] = 0x60 + i; }
for (let i = 1; i <= 24; i++) VK["F" + i] = 0x6F + i;

const QUALITY = {
  low: { q: 40, mw: 1280, fps: 8 },
  med: { q: 60, mw: 1920, fps: 12 },
  high: { q: 80, mw: 3840, fps: 15 },
};

// ---------- session state ----------
let ws = null, ch = null, phase = "idle", userClosed = false;
let recvChain = Promise.resolve(), sendChain = Promise.resolve();
let creds = null; // { id, password, remember, rememberedKey }
const canvas = $("screen"), g = canvas.getContext("2d");
let frames = 0, bytes = 0;
const pressed = new Set();

function toast(msg, ms = 3000) {
  const t = $("toast");
  t.textContent = msg; t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => (t.hidden = true), ms);
}

function showLogin(msg) {
  $("viewer").hidden = true; $("login").hidden = false;
  $("connectBtn").disabled = false;
  $("loginStatus").textContent = msg || "";
  if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
}

function send(obj) {
  if (!ch || phase !== "live") return;
  const c = ch, w = ws;
  // Serialize: counters must reach the laptop in order.
  sendChain = sendChain.then(async () => { const m = await c.sealJSON(obj); if (w.readyState === 1) w.send(m); }).catch(() => {});
}

function storedKey(id) {
  try { return JSON.parse(localStorage.getItem("mirage:key:" + id)); } catch { return null; }
}

function connect() {
  const id = $("agentId").value.trim().toLowerCase();
  const password = normalizePassword($("password").value);
  const remember = $("remember").checked;
  const rememberedKey = storedKey(id);
  if (!id || (!password && !rememberedKey)) return showLogin("Enter the laptop ID and password.");
  localStorage.setItem("mirage:lastId", id);
  creds = { id, password, remember, rememberedKey };
  $("connectBtn").disabled = true;
  $("loginStatus").textContent = "Connecting…";
  userClosed = false; phase = "hello"; ch = null;
  recvChain = Promise.resolve(); sendChain = Promise.resolve();
  const proto = location.protocol === "https:" ? "wss" : "ws";
  ws = new WebSocket(`${proto}://${location.host}/viewer?id=${encodeURIComponent(id)}`);
  ws.binaryType = "arraybuffer";
  const mine = ws;
  ws.onmessage = (ev) => {
    if (typeof ev.data === "string") return;
    recvChain = recvChain.then(() => onMessage(ev.data)).catch((e) => { console.error(e); if (ws === mine) fail("Connection error: " + e.message); });
  };
  ws.onclose = (ev) => {
    if (ws !== mine) return;
    const prev = phase, wasLive = prev === "live";
    releaseAll(); phase = "idle";
    if (userClosed) return showLogin("Disconnected.");
    if (ev.code === 4404) return showLogin("Laptop is offline (or the ID is wrong). Is it switched on and connected to the internet?");
    if (ev.code === 4409) return showLogin("Another device connected to this laptop.");
    if (prev !== "failed") showLogin(wasLive ? "Connection lost: " + (ev.reason || "network") : "Could not connect to the relay. Check your internet, and if you've retried several times, wait a minute and try once more.");
  };
}

function fail(msg) {
  phase = "failed";
  showLogin(msg);
  try { ws.close(); } catch {}
}

function plainError(buf) {
  const b = new Uint8Array(buf);
  if (b.length < 4 || dec.decode(b.subarray(0, 4)) !== "MIRX") return null;
  return dec.decode(b.subarray(4));
}

async function onMessage(buf) {
  const err = plainError(buf);
  if (err) {
    if (err === "auth") {
      if (creds.rememberedKey && !creds.password) localStorage.removeItem("mirage:key:" + creds.id);
      return fail("Wrong password.");
    }
    if (err === "locked") return fail("Too many wrong passwords. The laptop is refusing connections for 10 minutes.");
    if (err === "offline") return fail("Laptop is offline (or the ID is wrong). Make sure it's switched on and connected to the internet.");
    if (err === "replaced") return fail("Another device connected to this laptop.");
    return fail("Laptop refused the connection (" + err + ").");
  }
  if (phase === "hello") {
    const h = parseAgentHello(buf);
    if (!h) return fail("Unexpected reply from the laptop.");
    let k;
    const rk = creds.rememberedKey;
    if (!creds.password && rk && rk.salt === hex(h.salt)) k = unhex(rk.k);
    else if (creds.password) {
      $("loginStatus").textContent = "Checking password…";
      k = await deriveKey(creds.password, h.salt, h.iter);
    } else {
      localStorage.removeItem("mirage:key:" + creds.id);
      return fail("The laptop's password changed. Enter the new password.");
    }
    creds.k = k; creds.salt = h.salt;
    const vn = crypto.getRandomValues(new Uint8Array(32));
    ch = await Channel.create(k, h.agentNonce, vn);
    ws.send(viewerHello(vn, await ch.sealJSON({ t: "auth" })));
    phase = "auth";
    return;
  }
  const p = await ch.open(buf);
  if (p[0] === KIND_JSON) {
    const m = JSON.parse(dec.decode(p.subarray(1)));
    if (m.t === "ok" && phase === "auth") {
      phase = "live";
      if (creds.remember) localStorage.setItem("mirage:key:" + creds.id, JSON.stringify({ salt: hex(creds.salt), k: hex(creds.k) }));
      else localStorage.removeItem("mirage:key:" + creds.id);
      $("password").value = "";
      refreshRemembered();
      $("login").hidden = true; $("viewer").hidden = false;
      $("hostName").textContent = m.host || creds.id;
      setBlackout(false);
      setCamera(false);
      applyQuality();
      canvas.focus();
    } else if (m.t === "status") {
      toast("Laptop: " + m.msg, 5000);
    } else if (m.t === "priv") {
      setBlackout(!!m.on);
      if (!m.ok) toast("Blackout unavailable: " + (m.msg || "not supported on this laptop"), 5000);
    } else if (m.t === "cam") {
      setCamera(!!m.on);
      if (!m.ok) toast("Camera unavailable: " + (m.msg || "could not open the camera"), 5000);
    }
    return;
  }
  if (p[0] === KIND_FRAME && phase === "live") {
    const dv = new DataView(p.buffer, p.byteOffset);
    const w = dv.getUint16(1), h = dv.getUint16(3);
    const bmp = await createImageBitmap(new Blob([p.subarray(5)], { type: "image/jpeg" }));
    if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; fit(); }
    g.drawImage(bmp, 0, 0);
    bmp.close();
    frames++; bytes += p.length;
    send({ t: "ack" });
  }
}

function applyQuality() {
  const q = QUALITY[$("quality").value] || QUALITY.med;
  send({ t: "cfg", ...q });
}

function fit() {
  const st = $("stage").getBoundingClientRect();
  if (!canvas.width || !st.width) return;
  const s = Math.min(st.width / canvas.width, st.height / canvas.height);
  canvas.style.width = Math.floor(canvas.width * s) + "px";
  canvas.style.height = Math.floor(canvas.height * s) + "px";
}
addEventListener("resize", fit);
new ResizeObserver(fit).observe($("stage"));

setInterval(() => {
  if (phase === "live") $("stats").textContent = `${frames} fps · ${Math.round((bytes * 8) / 1000)} kbps`;
  frames = 0; bytes = 0;
}, 1000);

// ---------- mouse & touch ----------
function norm(e) {
  const r = canvas.getBoundingClientRect();
  return { x: Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)), y: Math.min(1, Math.max(0, (e.clientY - r.top) / r.height)) };
}

let pendingMove = null, moveScheduled = false;
function moveTo(p) {
  if (!moveScheduled) {
    moveScheduled = true;
    requestAnimationFrame(() => { moveScheduled = false; if (pendingMove) send({ t: "m", ...pendingMove }); pendingMove = null; });
  }
  pendingMove = p;
}
function moveNow(p) { pendingMove = null; send({ t: "m", ...p }); }

const touches = new Map();
let touch = null; // single-finger gesture state
let scrollAcc = 0, lastTwoY = null;

canvas.addEventListener("contextmenu", (e) => e.preventDefault());

canvas.addEventListener("pointerdown", (e) => {
  e.preventDefault();
  canvas.focus();
  if (e.pointerType === "mouse") {
    canvas.setPointerCapture(e.pointerId);
    moveNow(norm(e));
    const b = e.button === 1 ? 1 : e.button === 2 ? 2 : 0;
    send({ t: "b", b, d: true });
    return;
  }
  touches.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (touches.size === 1) {
    const p = norm(e);
    touch = { sx: e.clientX, sy: e.clientY, t: Date.now(), dragging: false, p };
    touch.timer = setTimeout(() => { // long press = right click
      if (touch && !touch.dragging) { moveNow(p); send({ t: "b", b: 2, d: true }); send({ t: "b", b: 2, d: false }); touch.done = true; }
    }, 550);
  } else {
    if (touch) { clearTimeout(touch.timer); if (touch.dragging) send({ t: "b", b: 0, d: false }); touch = null; }
    lastTwoY = avgY(); scrollAcc = 0;
  }
});

function avgY() { let s = 0; for (const t of touches.values()) s += t.y; return s / touches.size; }

canvas.addEventListener("pointermove", (e) => {
  if (e.pointerType === "mouse") { if (phase === "live") moveTo(norm(e)); return; }
  if (!touches.has(e.pointerId)) return;
  touches.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (touches.size >= 2) {
    const y = avgY();
    scrollAcc += y - lastTwoY; lastTwoY = y;
    while (Math.abs(scrollAcc) >= 25) { const dir = Math.sign(scrollAcc); send({ t: "w", dx: 0, dy: dir * 120 }); scrollAcc -= dir * 25; }
    return;
  }
  if (!touch || touch.done) return;
  if (!touch.dragging && Math.hypot(e.clientX - touch.sx, e.clientY - touch.sy) > 10) {
    clearTimeout(touch.timer);
    touch.dragging = true;
    moveNow(touch.p);
    send({ t: "b", b: 0, d: true }); // one-finger drag = drag with left button
  }
  if (touch.dragging) moveTo(norm(e));
});

function endPointer(e) {
  if (e.pointerType === "mouse") {
    const b = e.button === 1 ? 1 : e.button === 2 ? 2 : 0;
    if (e.type === "pointerup") { moveNow(norm(e)); send({ t: "b", b, d: false }); }
    return;
  }
  touches.delete(e.pointerId);
  if (!touch) return;
  clearTimeout(touch.timer);
  if (touch.dragging) { moveNow(norm(e)); send({ t: "b", b: 0, d: false }); }
  else if (!touch.done && e.type === "pointerup") { moveNow(touch.p); send({ t: "b", b: 0, d: true }); send({ t: "b", b: 0, d: false }); }
  touch = null;
}
canvas.addEventListener("pointerup", endPointer);
canvas.addEventListener("pointercancel", endPointer);

canvas.addEventListener("wheel", (e) => {
  e.preventDefault();
  const scale = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 800 : 1;
  const dy = Math.round((-e.deltaY * scale * 120) / 100), dx = Math.round((e.deltaX * scale * 120) / 100);
  if (dx || dy) send({ t: "w", dx, dy });
}, { passive: false });

// ---------- keyboard ----------
function keyEvent(e, down) {
  if (phase !== "live") return;
  const vk = VK[e.code];
  if (vk) {
    e.preventDefault();
    if (down) pressed.add(vk); else pressed.delete(vk);
    send({ t: "k", vk, d: down, e: e.code === "NumpadEnter" });
  } else if (down && e.key && e.key.length === 1) {
    e.preventDefault();
    send({ t: "txt", s: e.key });
  }
}
canvas.addEventListener("keydown", (e) => keyEvent(e, true));
canvas.addEventListener("keyup", (e) => keyEvent(e, false));

function releaseAll() {
  for (const vk of pressed) send({ t: "k", vk, d: false });
  pressed.clear();
}
canvas.addEventListener("blur", releaseAll);
addEventListener("blur", releaseAll);

// On-screen keyboard (phones): type into a hidden textarea and forward text.
const kb = $("kbInput");
const SENTINEL = "  ";
function tap(vk) { send({ t: "k", vk, d: true }); send({ t: "k", vk, d: false }); }
$("kbBtn").addEventListener("click", () => { kb.value = SENTINEL; kb.focus(); });
kb.addEventListener("keydown", (e) => {
  if (e.key === "Enter") { e.preventDefault(); tap(13); }
  else if (e.key === "Backspace" && e.keyCode !== 229) { e.preventDefault(); tap(8); }
  else if (VK[e.code] && (e.key.length > 1 || e.ctrlKey || e.altKey)) { e.preventDefault(); tap(VK[e.code]); }
});
kb.addEventListener("input", (e) => {
  if (e.inputType === "deleteContentBackward") tap(8);
  else if (e.inputType === "insertLineBreak") tap(13);
  else if (e.data) send({ t: "txt", s: e.data });
  else if (kb.value.length > SENTINEL.length) send({ t: "txt", s: kb.value.slice(SENTINEL.length) });
  kb.value = SENTINEL;
});

const COMBOS = { win: [0x5B], esc: [0x1B], tab: [0x09], alttab: [0x12, 0x09], taskmgr: [0x11, 0x10, 0x1B] };
document.querySelectorAll("[data-key]").forEach((b) => b.addEventListener("click", () => {
  const keys = COMBOS[b.dataset.key];
  keys.forEach((vk) => send({ t: "k", vk, d: true }));
  keys.slice().reverse().forEach((vk) => send({ t: "k", vk, d: false }));
  canvas.focus();
}));

// ---------- toolbar & login ----------
let blackout = false;
function setBlackout(on) {
  blackout = on;
  const b = $("privBtn");
  b.textContent = "Blackout: " + (on ? "ON" : "off");
  b.classList.toggle("active", on);
}
$("privBtn").addEventListener("click", () => { send({ t: "priv", d: !blackout }); canvas.focus(); });
let camera = false;
function setCamera(on) {
  camera = on;
  const b = $("camBtn");
  b.textContent = "Camera: " + (on ? "ON" : "off");
  b.classList.toggle("active", on);
  // Controlling the desktop while watching the webcam makes no sense; relabel.
  canvas.style.cursor = on ? "default" : "";
}
$("camBtn").addEventListener("click", () => { send({ t: "cam", d: !camera }); canvas.focus(); });
$("quality").addEventListener("change", () => { localStorage.setItem("mirage:quality", $("quality").value); applyQuality(); canvas.focus(); });
$("fsBtn").addEventListener("click", () => {
  if (document.fullscreenElement) document.exitFullscreen(); else $("viewer").requestFullscreen?.().catch(() => {});
});
$("discBtn").addEventListener("click", () => { userClosed = true; send({ t: "bye" }); releaseAll(); setTimeout(() => ws && ws.close(), 100); });
$("loginForm").addEventListener("submit", (e) => { e.preventDefault(); connect(); });

function refreshRemembered() {
  const has = !!storedKey($("agentId").value.trim().toLowerCase());
  $("password").required = !has;
  $("password").placeholder = has ? "Remembered on this device" : "";
  if (has) $("remember").checked = true;
}
$("agentId").addEventListener("input", refreshRemembered);

$("agentId").value = localStorage.getItem("mirage:lastId") || "";
$("quality").value = localStorage.getItem("mirage:quality") || (matchMedia("(max-width: 700px)").matches ? "low" : "med");
refreshRemembered();
if (!window.isSecureContext) showLogin("This page must be opened over https:// for encryption to work.");
