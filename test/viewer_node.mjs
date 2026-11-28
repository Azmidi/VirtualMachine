// Drives the real browser crypto code (web/crypto.js) from Node against a
// running relay + agent:  node test/viewer_node.mjs ws://localhost:18080 ID PASSWORD
import { Channel, parseAgentHello, deriveKey, viewerHello, normalizePassword, KIND_FRAME } from "../cmd/relay/web/crypto.js";
const [base, id, pw] = process.argv.slice(2);
const ws = new WebSocket(`${base}/viewer?id=${id}`);
ws.binaryType = "arraybuffer";
let ch, phase = "hello", frames = 0, chain = Promise.resolve();
const done = (code, msg) => { console.log(msg); process.exit(code); };
setTimeout(() => done(1, "timeout"), 20000);
const sendJ = (o) => (chain2 = chain2.then(async () => ws.send(await ch.sealJSON(o))));
let chain2 = Promise.resolve();
ws.onmessage = (ev) => { chain = chain.then(async () => {
  const b = new Uint8Array(ev.data);
  if (new TextDecoder().decode(b.subarray(0, 4)) === "MIRX") done(2, "refused: " + new TextDecoder().decode(b.subarray(4)));
  if (phase === "hello") {
    const h = parseAgentHello(ev.data);
    const k = await deriveKey(normalizePassword(pw), h.salt, h.iter);
    const vn = crypto.getRandomValues(new Uint8Array(32));
    ch = await Channel.create(k, h.agentNonce, vn);
    ws.send(viewerHello(vn, await ch.sealJSON({ t: "auth" })));
    phase = "auth"; return;
  }
  const p = await ch.open(ev.data);
  if (phase === "auth") { console.log("auth ok:", new TextDecoder().decode(p.subarray(1))); phase = "live"; sendJ({ t: "cfg", q: 50, mw: 320, fps: 10 }); return; }
  if (p[0] === KIND_FRAME) {
    const dv = new DataView(p.buffer, p.byteOffset);
    frames++;
    console.log(`frame ${frames}: ${dv.getUint16(1)}x${dv.getUint16(3)} jpeg=${p[5] === 0xff && p[6] === 0xd8} ${p.length} bytes`);
    sendJ({ t: "ack" });
    if (frames === 4) { sendJ({ t: "txt", s: "from-node" }); sendJ({ t: "k", vk: 13, d: true }); sendJ({ t: "k", vk: 13, d: false }); sendJ({ t: "bye" }); setTimeout(() => done(0, "PASS"), 500); }
  }
}).catch((e) => done(1, "error: " + e)); };
