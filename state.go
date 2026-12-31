package main

// Everything the panel keeps lives in one file, <dir>/state.json (0600):
// the panel login, the Google Drive credentials, the XDRIVE settings and the
// clients. A backup is a copy of this file.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type PanelCfg struct {
	User       string `json:"user"`
	PassHash   string `json:"passHash"`
	Listen     string `json:"listen"`   // "0.0.0.0:23456"
	BasePath   string `json:"basePath"` // "/a1b2c3/"
	PublicHost string `json:"publicHost,omitempty"`
	Domain     string `json:"domain,omitempty"`
	AcmeEmail  string `json:"acmeEmail,omitempty"`
	CertFile   string `json:"certFile,omitempty"`
	KeyFile    string `json:"keyFile,omitempty"`
	Managed    bool   `json:"managed,omitempty"` // certificate obtained by this panel
}

type GoogleCfg struct {
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
	RefreshToken string `json:"refreshToken,omitempty"`
	FolderID     string `json:"folderId,omitempty"`
	FolderName   string `json:"folderName,omitempty"`
	Account      string `json:"account,omitempty"` // Google account e-mail, when known
	LastTest     string `json:"lastTest,omitempty"`
	LastTestOK   bool   `json:"lastTestOk,omitempty"`
}

func (g GoogleCfg) Ready() bool {
	return g.ClientID != "" && g.ClientSecret != "" && g.RefreshToken != "" && g.FolderID != ""
}

// XDCfg: VLESS Encryption keys and the xdriveSettings tuning. 0 / "" means
// Xray's own default.
type XDCfg struct {
	Decryption   string `json:"decryption,omitempty"`
	Encryption   string `json:"encryption,omitempty"`
	SegmentBytes int    `json:"segmentBytes,omitempty"`
	FlushMs      int    `json:"flushIntervalMs,omitempty"`
	PollMs       int    `json:"pollIntervalMs,omitempty"`
	MaxPollMs    int    `json:"maxPollIntervalMs,omitempty"`
	SessionTTL   int    `json:"sessionTtlSeconds,omitempty"`
	Concurrency  int    `json:"concurrency,omitempty"`
	EagerMs      int    `json:"eagerWindowMs,omitempty"`
	FrontAddress string `json:"frontAddress,omitempty"` // domain fronting: IP/host the client dials
	FrontSNI     string `json:"frontSni,omitempty"`     // domain fronting: TLS server name
	LogLevel     string `json:"logLevel,omitempty"`     // server and client configs; "" = warning
	ApiPort      int    `json:"apiPort,omitempty"`      // Xray stats API, 127.0.0.1 only
	SocksPort    int    `json:"socksPort,omitempty"`    // client config's local SOCKS port
}

type Client struct {
	ID       string  `json:"id"` // VLESS UUID, also the stats key
	Name     string  `json:"name"`
	Token    string  `json:"token"` // subscription link token
	Enabled  bool    `json:"enabled"`
	QuotaGB  float64 `json:"quotaGb,omitempty"`
	Expire   string  `json:"expire,omitempty"` // YYYY-MM-DD, last day it works
	Up       int64   `json:"up"`
	Down     int64   `json:"down"`
	Note     string  `json:"note,omitempty"`
	Off      string  `json:"off,omitempty"` // why the panel turned it off: quota | expired
	Created  int64   `json:"created"`
	LastSeen int64   `json:"lastSeen,omitempty"`
}

func (c *Client) Used() int64 { return c.Up + c.Down }

// Active: on, under its quota and not expired.
func (c *Client) Active(now time.Time) (bool, string) {
	if !c.Enabled {
		return false, "off"
	}
	if c.QuotaGB > 0 && float64(c.Used()) >= c.QuotaGB*(1<<30) {
		return false, "quota"
	}
	if c.Expire != "" {
		if d, err := time.ParseInLocation("2006-01-02", c.Expire, time.Local); err == nil && now.After(d.Add(24*time.Hour)) {
			return false, "expired"
		}
	}
	return true, ""
}

type Store struct {
	mu      sync.Mutex
	dir     string
	mtime   time.Time // state.json as last read or written by this process
	Panel   PanelCfg  `json:"panel"`
	Google  GoogleCfg `json:"google"`
	XD      XDCfg     `json:"xdrive"`
	Clients []*Client `json:"clients"`
}

func statePath(dir string) string { return filepath.Join(dir, "state.json") }

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	if b, err := os.ReadFile(statePath(dir)); err == nil {
		if err := json.Unmarshal(b, s); err != nil {
			return nil, errors.New("state.json is damaged: " + err.Error())
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	s.Panel.BasePath = normBase(s.Panel.BasePath)
	if st, err := os.Stat(statePath(dir)); err == nil {
		s.mtime = st.ModTime()
	}
	return s, nil
}

// reloadLocked picks up a change another process made (the SSH menu, a
// restore) before this one writes, so neither overwrites the other.
func (s *Store) reloadLocked() {
	st, err := os.Stat(statePath(s.dir))
	if err != nil || !st.ModTime().After(s.mtime) {
		return
	}
	b, err := os.ReadFile(statePath(s.dir))
	if err != nil {
		return
	}
	n := &Store{}
	if json.Unmarshal(b, n) != nil {
		return
	}
	s.Panel, s.Google, s.XD, s.Clients = n.Panel, n.Google, n.XD, n.Clients
	s.Panel.BasePath = normBase(s.Panel.BasePath)
	s.mtime = st.ModTime()
}

func normBase(p string) string {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return "/"
	}
	return "/" + p + "/"
}

// Save writes state.json atomically. Callers hold no lock; Edit is the
// locked way to change and save.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := statePath(s.dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, statePath(s.dir)); err != nil {
		return err
	}
	if st, err := os.Stat(statePath(s.dir)); err == nil {
		s.mtime = st.ModTime()
	}
	return nil
}

func (s *Store) Edit(fn func(s *Store) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	if err := fn(s); err != nil {
		return err
	}
	return s.saveLocked()
}

// Read runs fn under the lock, for a consistent copy.
func (s *Store) Read(fn func(s *Store)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked()
	fn(s)
}

func (s *Store) client(id string) *Client {
	for _, c := range s.Clients {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
