package main

// The panel's own Xray: its own binary (/usr/local/lib/xdpanel/xray), its own
// config (<dir>/xray.json) and its own service (xdpanel-xray), so an Xray or
// another panel already on the server is never touched.

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	xrayDir     = "/usr/local/lib/xdpanel"
	xrayBin     = xrayDir + "/xray"
	xrayUnit    = "xdpanel-xray"
	panelUnit   = "xdpanel"
	xdInTag     = "xdrive-in"
	defaultSock = 10808
)

const driveHost = "www.googleapis.com"

var logLevels = map[string]bool{"debug": true, "info": true, "warning": true, "error": true, "none": true}

func logLevel(s *Store) string {
	if logLevels[s.XD.LogLevel] {
		return s.XD.LogLevel
	}
	return "warning"
}

func xrayConfigPath(dir string) string { return filepath.Join(dir, "xray.json") }

func run(timeout time.Duration, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return strings.TrimSpace(out.String()), err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		return strings.TrimSpace(out.String()), errors.New("timed out")
	}
}

func svc(args ...string) (string, error) { return run(30*time.Second, "systemctl", args...) }

func unitState(unit string) string {
	out, _ := svc("is-active", unit)
	if out == "" {
		return "unknown"
	}
	return strings.Fields(out)[0]
}

var verRe = regexp.MustCompile(`Xray (\d+\.\d+\.\d+)`)

func xrayVersion() string {
	if _, err := os.Stat(xrayBin); err != nil {
		return ""
	}
	out, _ := run(10*time.Second, xrayBin, "version")
	if m := verRe.FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// ---- latest release (checked at most every 6 hours) ----

var latestXray struct {
	sync.Mutex
	Ver string
	At  time.Time
	Err string
}

func xrayLatest(force bool) (string, string) {
	latestXray.Lock()
	defer latestXray.Unlock()
	if !force && time.Since(latestXray.At) < 6*time.Hour && latestXray.Ver != "" {
		return latestXray.Ver, ""
	}
	v, err := githubLatest("XTLS/Xray-core")
	latestXray.At = time.Now()
	if err != nil {
		latestXray.Err = err.Error()
		return latestXray.Ver, latestXray.Err
	}
	latestXray.Ver, latestXray.Err = strings.TrimPrefix(v, "v"), ""
	return latestXray.Ver, ""
}

func githubLatest(repo string) (string, error) {
	c := &http.Client{Timeout: 20 * time.Second}
	resp, err := c.Get("https://api.github.com/repos/" + repo + "/releases/latest")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errors.New("GitHub answered " + resp.Status)
	}
	var r struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", err
	}
	return r.Tag, nil
}

func httpGet(u string, max int64) ([]byte, error) {
	c := &http.Client{Timeout: 3 * time.Minute}
	resp, err := c.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, max))
}

var xrayInstallMu sync.Mutex

// installXray downloads Xray-core (ver like "26.12.22"; "" = latest), checks
// its SHA-256 against the release's .dgst file, tests it and swaps it in.
func installXray(dir, ver string, logf func(string, ...any)) error {
	xrayInstallMu.Lock()
	defer xrayInstallMu.Unlock()
	ver = strings.TrimPrefix(strings.TrimSpace(asciiDigits(ver)), "v")
	if ver == "" {
		v, err := xrayLatest(true)
		if v == "" {
			return fmt.Errorf("could not ask GitHub for the latest Xray: %s", err)
		}
		ver = v
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(ver) {
		return errors.New("version must look like 26.12.22")
	}
	asset := map[string]string{"amd64": "Xray-linux-64.zip", "arm64": "Xray-linux-arm64-v8a.zip"}[runtime.GOARCH]
	if asset == "" {
		return errors.New("unsupported architecture " + runtime.GOARCH)
	}
	base := "https://github.com/XTLS/Xray-core/releases/download/v" + ver + "/"
	logf("Downloading Xray %s (%s) ...", ver, asset)
	zb, err := httpGet(base+asset, 200<<20)
	if err != nil {
		return err
	}
	if dg, err := httpGet(base+asset+".dgst", 1<<16); err == nil {
		sum := sha256.Sum256(zb)
		if !strings.Contains(strings.ToLower(string(dg)), hex.EncodeToString(sum[:])) {
			return errors.New("checksum mismatch, Xray not installed")
		}
	} else {
		logf("Warning: no checksum file (%v)", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		return err
	}
	var bin []byte
	for _, f := range zr.File {
		if f.Name == "xray" {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			bin, err = io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return err
			}
		}
	}
	if len(bin) == 0 {
		return errors.New("xray not found in the download")
	}
	if err := os.MkdirAll(xrayDir, 0o755); err != nil {
		return err
	}
	tmp := xrayBin + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	if out, err := run(15*time.Second, tmp, "version"); err != nil || !strings.Contains(out, ver) {
		os.Remove(tmp)
		return fmt.Errorf("the downloaded Xray does not run: %v %s", err, out)
	}
	if cfg := xrayConfigPath(dir); fileExists(cfg) {
		if out, err := run(20*time.Second, tmp, "run", "-test", "-c", cfg); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("the current config does not work with Xray %s, nothing changed:\n%s", ver, lastLines(out, 4))
		}
	}
	if old, err := os.ReadFile(xrayBin); err == nil {
		_ = os.WriteFile(xrayBin+".old", old, 0o755)
	}
	if err := os.Rename(tmp, xrayBin); err != nil {
		return err
	}
	logf("Xray %s installed.", ver)
	if fileExists(xrayConfigPath(dir)) {
		if _, err := svc("restart", xrayUnit); err != nil {
			logf("Could not restart %s: %v", xrayUnit, err)
		}
	}
	return nil
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// ---- VLESS Encryption keys ----

var encRe = regexp.MustCompile(`"(decryption|encryption)":\s*"([^"]+)"`)

// newVlessEnc runs "xray vlessenc" and takes the X25519 pair (short enough
// for a QR code).
func newVlessEnc() (dec, enc string, err error) {
	if !fileExists(xrayBin) {
		return "", "", errors.New("Xray is not installed yet")
	}
	out, err := run(15*time.Second, xrayBin, "vlessenc")
	if err != nil {
		return "", "", fmt.Errorf("xray vlessenc: %v %s", err, out)
	}
	for _, m := range encRe.FindAllStringSubmatch(out, -1) {
		if m[1] == "decryption" && dec == "" {
			dec = m[2]
		}
		if m[1] == "encryption" && enc == "" {
			enc = m[2]
		}
	}
	if dec == "" || enc == "" {
		return "", "", errors.New("unexpected xray vlessenc output")
	}
	return dec, enc, nil
}

// ---- configs ----

func xdriveSettings(s *Store, client bool) map[string]any {
	g, x := s.Google, s.XD
	m := map[string]any{
		"service":      "google-drive",
		"remoteFolder": g.FolderID,
		"secrets":      []string{g.ClientID, g.ClientSecret, g.RefreshToken},
	}
	set := func(k string, v int) {
		if v > 0 {
			m[k] = v
		}
	}
	set("segmentBytes", x.SegmentBytes)
	set("flushIntervalMs", x.FlushMs)
	set("pollIntervalMs", x.PollMs)
	set("maxPollIntervalMs", x.MaxPollMs)
	set("eagerWindowMs", x.EagerMs)
	if client {
		set("concurrency", x.Concurrency) // the ring size comes from the client
	} else {
		set("sessionTtlSeconds", x.SessionTTL)
	}
	return m
}

var privateNets = []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.168.0.0/16", "fc00::/7", "fe80::/10", "::1/128"}

// serverConfig: the inbound binds nothing (XDRIVE only polls Google Drive),
// so listen/port are placeholders. Stats go through the API on 127.0.0.1.
func serverConfig(s *Store, now time.Time) map[string]any {
	clients := []map[string]any{}
	for _, c := range s.Clients {
		if ok, _ := c.Active(now); ok {
			clients = append(clients, map[string]any{"id": c.ID, "email": c.ID})
		}
	}
	return map[string]any{
		"log":    map[string]any{"loglevel": logLevel(s)},
		"api":    map[string]any{"tag": "api", "listen": fmt.Sprintf("127.0.0.1:%d", s.XD.ApiPort), "services": []string{"StatsService"}},
		"stats":  map[string]any{},
		"policy": map[string]any{"levels": map[string]any{"0": map[string]any{"statsUserUplink": true, "statsUserDownlink": true}}},
		"inbounds": []any{map[string]any{
			"tag": xdInTag, "listen": "127.0.0.1", "port": 10000, "protocol": "vless",
			"settings": map[string]any{"clients": clients, "decryption": s.XD.Decryption},
			"streamSettings": map[string]any{
				"network":        "xdrive",
				"xdriveSettings": xdriveSettings(s, false),
			},
		}},
		"outbounds": []any{
			map[string]any{"tag": "direct", "protocol": "freedom"},
			map[string]any{"tag": "block", "protocol": "blackhole"},
		},
		"routing": map[string]any{"rules": []any{
			map[string]any{"type": "field", "ip": privateNets, "outboundTag": "block"},
		}},
	}
}

// clientConfig: a complete Xray config for v2rayNG / v2rayN / Hiddify
// (custom config import or JSON subscription).
func clientConfig(s *Store, c *Client) map[string]any {
	sock := s.XD.SocksPort
	if sock == 0 {
		sock = defaultSock
	}
	stream := map[string]any{"network": "xdrive", "xdriveSettings": xdriveSettings(s, true)}
	// Since Xray 26.12 the client dials the outbound's address for every
	// Google request (it acts as the front), so it must be a Google host,
	// never a placeholder. The fronting field replaces it.
	dial := driveHost
	if s.XD.FrontAddress != "" {
		dial = s.XD.FrontAddress
		stream["address"] = s.XD.FrontAddress
	}
	if s.XD.FrontSNI != "" {
		stream["security"] = "tls"
		stream["tlsSettings"] = map[string]any{"serverName": s.XD.FrontSNI}
	}
	return map[string]any{
		"remarks": "XDPanel " + c.Name,
		"log":     map[string]any{"loglevel": logLevel(s)},
		"dns":     map[string]any{"servers": []string{"1.1.1.1", "8.8.8.8"}},
		"inbounds": []any{
			map[string]any{"tag": "socks", "listen": "127.0.0.1", "port": sock, "protocol": "socks",
				"settings": map[string]any{"udp": true},
				"sniffing": map[string]any{"enabled": true, "destOverride": []string{"http", "tls"}}},
			map[string]any{"tag": "http", "listen": "127.0.0.1", "port": sock + 1, "protocol": "http"},
		},
		"outbounds": []any{
			map[string]any{
				"tag": "proxy", "protocol": "vless",
				"settings":       map[string]any{"address": dial, "port": 443, "id": c.ID, "encryption": s.XD.Encryption},
				"mux":            map[string]any{"enabled": true},
				"streamSettings": stream,
			},
			map[string]any{"tag": "direct", "protocol": "freedom"},
		},
		"routing": map[string]any{"domainStrategy": "AsIs", "rules": []any{
			map[string]any{"type": "field", "ip": privateNets, "outboundTag": "direct"},
		}},
	}
}

var applyMu sync.Mutex

// applyXray writes the server config, tests it with Xray and (re)starts the
// service. Without Google Drive, keys or Xray, the service is stopped.
func applyXray(s *Store) error {
	applyMu.Lock()
	defer applyMu.Unlock()
	var cfg map[string]any
	ready := false
	err := s.Edit(func(s *Store) error {
		if s.XD.ApiPort == 0 {
			s.XD.ApiPort = freeLocalPort()
		}
		if s.XD.Decryption == "" && fileExists(xrayBin) {
			d, e, err := newVlessEnc()
			if err != nil {
				return err
			}
			s.XD.Decryption, s.XD.Encryption = d, e
		}
		ready = s.Google.Ready() && s.XD.Decryption != "" && fileExists(xrayBin)
		if ready {
			cfg = serverConfig(s, time.Now())
		}
		return nil
	})
	if err != nil {
		return err
	}
	path := xrayConfigPath(s.dir)
	if !ready {
		svc("stop", xrayUnit)
		return nil
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	old, _ := os.ReadFile(path)
	if bytes.Equal(old, b) && unitState(xrayUnit) == "active" {
		return nil
	}
	tmp := strings.TrimSuffix(path, ".json") + ".new.json" // Xray picks the format from the extension
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if out, err := run(20*time.Second, xrayBin, "run", "-test", "-c", tmp); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("Xray rejected the config: %s", lastLines(out, 3))
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	svc("enable", xrayUnit)
	if out, err := svc("restart", xrayUnit); err != nil {
		return fmt.Errorf("restart %s: %v %s", xrayUnit, err, out)
	}
	return nil
}

// ---- traffic ----

// queryStats reads and resets the per-user counters: id -> [up, down].
func queryStats(port int) (map[string][2]int64, error) {
	out, err := run(10*time.Second, xrayBin, "api", "statsquery", "--server="+fmt.Sprintf("127.0.0.1:%d", port), "-pattern", "user>>>", "-reset")
	if err != nil {
		return nil, fmt.Errorf("%v %s", err, lastLines(out, 2))
	}
	var r struct {
		Stat []struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		} `json:"stat"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return nil, err
	}
	res := map[string][2]int64{}
	for _, st := range r.Stat {
		p := strings.Split(st.Name, ">>>") // user>>>ID>>>traffic>>>uplink
		if len(p) != 4 {
			continue
		}
		v, _ := strconv.ParseInt(strings.Trim(string(st.Value), `"`), 10, 64)
		cur := res[p[1]]
		if p[3] == "uplink" {
			cur[0] += v
		} else {
			cur[1] += v
		}
		res[p[1]] = cur
	}
	return res, nil
}

// statsLoop adds traffic every 30 s and turns off clients that ran out of
// quota or time (Xray restarts only when the client list changes).
func statsLoop(s *Store) {
	t := time.NewTicker(30 * time.Second)
	lastDay := time.Now().Day()
	for range t.C {
		if unitState(xrayUnit) == "active" {
			if st, err := queryStats(s.XD.ApiPort); err == nil && len(st) > 0 {
				now := time.Now().Unix()
				_ = s.Edit(func(s *Store) error {
					for id, v := range st {
						if c := s.client(id); c != nil {
							c.Up += v[0]
							c.Down += v[1]
							if v[0]+v[1] > 0 {
								c.LastSeen = now
							}
						}
					}
					return nil
				})
			}
		}
		changed := false
		now := time.Now()
		_ = s.Edit(func(s *Store) error {
			for _, c := range s.Clients {
				ok, why := c.Active(now)
				if !ok && why != "off" && c.Off != why {
					c.Off, changed = why, true
				}
				if ok && c.Off != "" {
					c.Off, changed = "", true
				}
			}
			return nil
		})
		if changed || now.Day() != lastDay {
			lastDay = now.Day()
			_ = applyXray(s)
		}
	}
}
