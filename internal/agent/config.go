package agent

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"mirage/internal/platform"
	"mirage/internal/proto"
)

// Config is stored at %APPDATA%\Mirage\config.json. The relay token and the
// password-derived key are encrypted with Windows DPAPI (only this Windows user
// can decrypt them). The password itself is never stored.
type Config struct {
	RelayURL   string `json:"relay_url"`
	AgentID    string `json:"agent_id"`
	TokenEnc   []byte `json:"relay_token_dpapi"`
	KeyEnc     []byte `json:"key_dpapi"`
	Salt       []byte `json:"salt"`
	Iterations int    `json:"iterations"`
	KeepAwake  bool   `json:"keep_awake"`
}

func ConfigPath() string { return filepath.Join(platform.ConfigDir(), "config.json") }

func LoadConfig() (*Config, error) {
	b, err := os.ReadFile(ConfigPath())
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) Save() error {
	if err := os.MkdirAll(platform.ConfigDir(), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := ConfigPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ConfigPath())
}

// SetSecrets stores the relay token and a fresh password-derived key.
func (c *Config) SetSecrets(token, password string) error {
	c.Salt = proto.Random(proto.SaltLen)
	c.Iterations = proto.DefaultIter
	k, err := proto.DeriveKey(password, c.Salt, c.Iterations)
	if err != nil {
		return err
	}
	if c.KeyEnc, err = platform.Protect(k); err != nil {
		return err
	}
	if token != "" {
		if c.TokenEnc, err = platform.Protect([]byte(token)); err != nil {
			return err
		}
	}
	return nil
}

// Agent builds a runnable agent from the stored config.
func (c *Config) Agent(d platform.Desktop) (*Agent, error) {
	tok, err := platform.Unprotect(c.TokenEnc)
	if err != nil {
		return nil, errors.New("cannot decrypt relay token (was the config copied from another user?)")
	}
	k, err := platform.Unprotect(c.KeyEnc)
	if err != nil {
		return nil, errors.New("cannot decrypt key (was the config copied from another user?)")
	}
	return &Agent{RelayURL: c.RelayURL, ID: c.AgentID, Token: string(tok), Key: k, Salt: c.Salt, Iter: c.Iterations, Desktop: d}, nil
}

const alphabet = "23456789abcdefghjkmnpqrstuvwxyz" // no 0/o/1/l/i confusion

func randomString(n int) string {
	var sb strings.Builder
	b := make([]byte, 1)
	for sb.Len() < n {
		rand.Read(b)
		if int(b[0]) < 256/len(alphabet)*len(alphabet) { // avoid modulo bias
			sb.WriteByte(alphabet[int(b[0])%len(alphabet)])
		}
	}
	return sb.String()
}

// NewAgentID returns a random 12-character ID.
func NewAgentID() string { return randomString(12) }

// NewPassword returns a random password with ~99 bits of entropy, e.g.
// "k7m2q-9xhtr-fe4bn-wq8ca".
func NewPassword() string {
	s := randomString(20)
	return s[0:5] + "-" + s[5:10] + "-" + s[10:15] + "-" + s[15:20]
}
