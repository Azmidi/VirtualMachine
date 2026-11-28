// Package proto implements Mirage's end-to-end encrypted session protocol.
//
// The relay server only forwards bytes between the agent (the Windows laptop)
// and the viewer (a browser). It never sees the password or the session keys,
// so it cannot read the screen or inject input.
//
// Handshake (all binary WebSocket messages):
//
//	agent  -> viewer : "MIR1" | salt[16] | iterations[u32 BE] | agentNonce[32]
//	viewer -> agent  : "MIR1" | viewerNonce[32] | Seal({"t":"auth"})
//	agent  -> viewer : Seal({"t":"ok", ...})
//
// The long-term key K = PBKDF2-SHA256(password, salt, iterations, 32).
// Session keys    = HKDF-SHA256(K, salt = agentNonce|viewerNonce, info = "mirage-v1 c2a" / "mirage-v1 a2c").
// Each sealed message is counter[u64 BE] | AES-256-GCM(ciphertext|tag) with
// nonce = 4-byte direction prefix | counter. Counters must strictly increase,
// which blocks replays and reordering. Both nonces are fresh per session, so
// a recorded session cannot be replayed into a new one.
package proto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

const (
	Magic         = "MIR1"
	SaltLen       = 16
	NonceLen      = 32
	KeyLen        = 32
	DefaultIter   = 310000
	MinIter       = 100000
	AgentHelloLen = 4 + SaltLen + 4 + NonceLen
	MaxMessage    = 16 << 20

	// Message kinds (first byte of decrypted payload).
	KindJSON  = 0
	KindFrame = 1
)

var (
	ErrBadHello = errors.New("malformed hello")
	ErrAuth     = errors.New("authentication failed")
	ErrReplay   = errors.New("replayed or reordered message")
	ErrShort    = errors.New("message too short")
	prefixC2A   = [4]byte{'c', '2', 'a', 0}
	prefixA2C   = [4]byte{'a', '2', 'c', 0}
	infoC2A     = []byte("mirage-v1 c2a")
	infoA2C     = []byte("mirage-v1 a2c")
)

// DeriveKey turns the user's password into the long-term key K.
func DeriveKey(password string, salt []byte, iter int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iter, KeyLen)
}

func Random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// AgentHello builds the first handshake message.
func AgentHello(salt []byte, iter int, agentNonce []byte) []byte {
	var b bytes.Buffer
	b.WriteString(Magic)
	b.Write(salt)
	binary.Write(&b, binary.BigEndian, uint32(iter))
	b.Write(agentNonce)
	return b.Bytes()
}

func ParseAgentHello(m []byte) (salt []byte, iter int, agentNonce []byte, err error) {
	if len(m) != AgentHelloLen || string(m[:4]) != Magic {
		return nil, 0, nil, ErrBadHello
	}
	salt = m[4 : 4+SaltLen]
	iter = int(binary.BigEndian.Uint32(m[4+SaltLen:]))
	agentNonce = m[8+SaltLen:]
	if iter < MinIter {
		return nil, 0, nil, ErrBadHello
	}
	return
}

// Channel is one direction-pair of an encrypted session.
type Channel struct {
	send, recv           cipher.AEAD
	sendPrefix, recvPfx  [4]byte
	sendCtr, lastRecvCtr uint64
}

// NewChannel derives the session keys. isAgent selects which direction is "send".
func NewChannel(k, agentNonce, viewerNonce []byte, isAgent bool) (*Channel, error) {
	salt := append(append([]byte{}, agentNonce...), viewerNonce...)
	c2a, err := hkdf.Key(sha256.New, k, salt, string(infoC2A), KeyLen)
	if err != nil {
		return nil, err
	}
	a2c, err := hkdf.Key(sha256.New, k, salt, string(infoA2C), KeyLen)
	if err != nil {
		return nil, err
	}
	mk := func(key []byte) cipher.AEAD {
		blk, _ := aes.NewCipher(key)
		g, _ := cipher.NewGCM(blk)
		return g
	}
	ch := &Channel{}
	if isAgent {
		ch.send, ch.sendPrefix, ch.recv, ch.recvPfx = mk(a2c), prefixA2C, mk(c2a), prefixC2A
	} else {
		ch.send, ch.sendPrefix, ch.recv, ch.recvPfx = mk(c2a), prefixC2A, mk(a2c), prefixA2C
	}
	return ch, nil
}

func nonce(p [4]byte, ctr uint64) []byte {
	n := make([]byte, 12)
	copy(n, p[:])
	binary.BigEndian.PutUint64(n[4:], ctr)
	return n
}

// Seal encrypts one message. Not safe for concurrent use.
func (c *Channel) Seal(plain []byte) []byte {
	c.sendCtr++
	out := make([]byte, 8, 8+len(plain)+16)
	binary.BigEndian.PutUint64(out, c.sendCtr)
	return c.send.Seal(out, nonce(c.sendPrefix, c.sendCtr), plain, nil)
}

// Open decrypts one message and enforces strictly increasing counters.
func (c *Channel) Open(m []byte) ([]byte, error) {
	if len(m) < 8+16 {
		return nil, ErrShort
	}
	ctr := binary.BigEndian.Uint64(m)
	if ctr <= c.lastRecvCtr {
		return nil, ErrReplay
	}
	p, err := c.recv.Open(nil, nonce(c.recvPfx, ctr), m[8:], nil)
	if err != nil {
		return nil, ErrAuth
	}
	c.lastRecvCtr = ctr
	return p, nil
}

// ViewerHello builds the viewer's reply: magic | viewerNonce | sealed auth.
func ViewerHello(viewerNonce, sealedAuth []byte) []byte {
	return append(append([]byte(Magic), viewerNonce...), sealedAuth...)
}

func ParseViewerHello(m []byte) (viewerNonce, sealed []byte, err error) {
	if len(m) < 4+NonceLen+8+16 || string(m[:4]) != Magic {
		return nil, nil, ErrBadHello
	}
	return m[4 : 4+NonceLen], m[4+NonceLen:], nil
}
