package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	port       = "8765"
	pbkdfIter  = 600_000
	tokenLife  = 90 * 24 * time.Hour
	minPassLen = 10
)

type Button struct {
	Label string `json:"label"`
	Keys  string `json:"keys,omitempty"`
	Run   string `json:"run,omitempty"`
}

type Config struct {
	mu       sync.Mutex
	path     string
	Salt     string               `json:"salt"`
	Hash     string               `json:"hash"`
	FilesDir string               `json:"files_dir"`
	Tokens   map[string]time.Time `json:"tokens"` // sha256 токена → срок
	Buttons  []Button             `json:"buttons"`
	SASSet   bool                 `json:"sas_policy_set,omitempty"`
}

func loadConfig(dir string) (*Config, error) {
	c := &Config{path: filepath.Join(dir, "config.json"), Tokens: map[string]time.Time{}}
	b, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		c.Buttons = []Button{
			{Label: "Диспетчер задач", Keys: "ctrl+shift+esc"},
			{Label: "Проводник", Keys: "win+e"},
			{Label: "Терминал", Run: "wt"},
			{Label: "Свернуть всё", Keys: "win+d"},
			{Label: "Закрыть окно", Keys: "alt+f4"},
		}
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(b, c)
	if c.Tokens == nil {
		c.Tokens = map[string]time.Time{}
	}
	return c, err
}

func (c *Config) save() error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.path)
}

func derive(pass string, salt []byte) []byte {
	k, err := pbkdf2.Key(sha256.New, pass, salt, pbkdfIter, 32)
	if err != nil {
		panic(err)
	}
	return k
}

func (c *Config) setPassword(p string) {
	salt := make([]byte, 16)
	rand.Read(salt)
	c.Salt, c.Hash = hex.EncodeToString(salt), hex.EncodeToString(derive(p, salt))
	c.Tokens = map[string]time.Time{} // выйти на всех устройствах
}

func (c *Config) checkPassword(p string) bool {
	salt, e1 := hex.DecodeString(c.Salt)
	want, e2 := hex.DecodeString(c.Hash)
	if e1 != nil || e2 != nil || len(want) != 32 || len(p) > 1024 {
		return false
	}
	return subtle.ConstantTimeCompare(derive(p, salt), want) == 1
}

func tokenHash(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (c *Config) newToken() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := rand.Text() + rand.Text()
	for k, e := range c.Tokens {
		if time.Now().After(e) {
			delete(c.Tokens, k)
		}
	}
	c.Tokens[tokenHash(t)] = time.Now().Add(tokenLife)
	return t, c.save()
}

func (c *Config) validToken(t string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.Tokens[tokenHash(t)]
	return ok && time.Now().Before(e)
}

func (c *Config) dropToken(t string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.Tokens, tokenHash(t))
	c.save()
}
