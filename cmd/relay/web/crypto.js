// End-to-end encryption for the Mirror viewer. Must match internal/proto/proto.go.
const enc = new TextEncoder();
const MAGIC = enc.encode("MIR1");
export const KIND_JSON = 0, KIND_FRAME = 1;

export function normalizePassword(pw) {
  return pw.trim().toLowerCase().replace(/\s+/g, "");
}

export function parseAgentHello(buf) {
  const b = new Uint8Array(buf);
  if (b.length !== 4 + 16 + 4 + 32 || !eq(b.subarray(0, 4), MAGIC)) return null;
  const iter = new DataView(b.buffer, b.byteOffset).getUint32(20);
  if (iter < 100000) return null;
  return { salt: b.slice(4, 20), iter, agentNonce: b.slice(24, 56) };
}

function eq(a, b) {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return false;
  return true;
}

// Long-term key K = PBKDF2-SHA256(password, salt, iter) -> 32 raw bytes.
export async function deriveKey(password, salt, iter) {
  const base = await crypto.subtle.importKey("raw", enc.encode(password), "PBKDF2", false, ["deriveBits"]);
  return new Uint8Array(await crypto.subtle.deriveBits({ name: "PBKDF2", hash: "SHA-256", salt, iterations: iter }, base, 256));
}

async function hkdfAes(k, salt, info) {
  const base = await crypto.subtle.importKey("raw", k, "HKDF", false, ["deriveKey"]);
  return crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt, info: enc.encode(info) },
    base, { name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
}

function iv(prefix, ctr) {
  const n = new Uint8Array(12);
  n.set(prefix);
  new DataView(n.buffer).setBigUint64(4, ctr);
  return n;
}

const P_C2A = new Uint8Array([99, 50, 97, 0]); // "c2a\0"
const P_A2C = new Uint8Array([97, 50, 99, 0]); // "a2c\0"

// Viewer side of an encrypted session.
export class Channel {
  static async create(k, agentNonce, viewerNonce) {
    const salt = new Uint8Array(64);
    salt.set(agentNonce); salt.set(viewerNonce, 32);
    const c = new Channel();
    c.sendKey = await hkdfAes(k, salt, "mirror-v1 c2a");
    c.recvKey = await hkdfAes(k, salt, "mirror-v1 a2c");
    c.sendCtr = 0n; c.lastRecv = 0n;
    return c;
  }
  async seal(plain) {
    const ctr = ++this.sendCtr;
    const ct = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv: iv(P_C2A, ctr) }, this.sendKey, plain));
    const out = new Uint8Array(8 + ct.length);
    new DataView(out.buffer).setBigUint64(0, ctr);
    out.set(ct, 8);
    return out;
  }
  // Callers must open messages one at a time, in arrival order.
  async open(buf) {
    const b = new Uint8Array(buf);
    if (b.length < 24) throw new Error("short message");
    const ctr = new DataView(b.buffer, b.byteOffset).getBigUint64(0);
    if (ctr <= this.lastRecv) throw new Error("replayed message");
    const p = new Uint8Array(await crypto.subtle.decrypt({ name: "AES-GCM", iv: iv(P_A2C, ctr) }, this.recvKey, b.subarray(8)));
    this.lastRecv = ctr;
    return p;
  }
  sealJSON(obj) {
    const j = enc.encode(JSON.stringify(obj));
    const p = new Uint8Array(1 + j.length);
    p[0] = KIND_JSON; p.set(j, 1);
    return this.seal(p);
  }
}

export function viewerHello(viewerNonce, sealedAuth) {
  const out = new Uint8Array(4 + 32 + sealedAuth.length);
  out.set(MAGIC); out.set(viewerNonce, 4); out.set(sealedAuth, 36);
  return out;
}
