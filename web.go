package main

import (
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/crypto/bcrypt"
)

//go:embed web
var webFS embed.FS

type App struct {
	s *Store

	smu      sync.Mutex
	sessions map[string]time.Time
	fails    map[string][]time.Time
}

const sessionCookie = "xdp_s"

func (a *App) PanelURL() string {
	var p PanelCfg
	a.s.Read(func(s *Store) { p = s.Panel })
	return panelURL(p)
}

func panelURL(p PanelCfg) string {
	scheme := "http"
	if p.CertFile != "" {
		scheme = "https"
	}
	host := p.PublicHost
	if p.CertFile != "" && p.Domain != "" {
		host = p.Domain
	}
	if host == "" {
		host = "SERVER-IP"
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host + portOf(p.Listen) + p.BasePath
}

func portOf(listen string) string {
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return ""
	}
	return ":" + port
}

func subURL(p PanelCfg, token string) string {
	u := panelURL(p)
	return u[:len(u)-len(p.BasePath)] + "/s/" + token
}

func serve(dir string) {
	s, err := OpenStore(dir)
	if err != nil {
		log.Fatal(err)
	}
	if s.Panel.PassHash == "" {
		initDefaults(dir, false)
		s, _ = OpenStore(dir)
	}
	a := &App{s: s, sessions: map[string]time.Time{}, fails: map[string][]time.Time{}}
	if err := applyXray(s); err != nil {
		log.Println("xray:", err)
	}
	go statsLoop(s)
	go renewLoop(s)

	var p PanelCfg
	s.Read(func(s *Store) { p = s.Panel })
	base := p.BasePath
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.StripPrefix(base, http.FileServer(http.FS(sub)))
	mux.HandleFunc("/s/", a.handleSub)
	mux.HandleFunc(base+"api/", a.handleAPI)
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Frame-Options", "DENY")
		static.ServeHTTP(w, r)
	})
	if base != "/" {
		mux.HandleFunc(strings.TrimSuffix(base, "/"), func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, base, http.StatusFound)
		})
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	}
	srv := &http.Server{Addr: p.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("XDPanel %s on %s", version, panelURL(p))
	if p.CertFile != "" && p.KeyFile != "" {
		rl := &certReloader{certFile: p.CertFile, keyFile: p.KeyFile}
		if _, err := rl.Get(nil); err == nil {
			srv.TLSConfig = &tls.Config{GetCertificate: rl.Get, MinVersion: tls.VersionTLS12}
			log.Fatal(srv.ListenAndServeTLS("", ""))
		}
		log.Println("certificate could not be loaded, serving plain HTTP:", err)
	}
	log.Fatal(srv.ListenAndServe())
}

// renewLoop renews a certificate this panel obtained, 30 days before expiry.
func renewLoop(s *Store) {
	for {
		time.Sleep(12 * time.Hour)
		var p PanelCfg
		s.Read(func(s *Store) { p = s.Panel })
		if !p.Managed || p.CertFile == "" {
			continue
		}
		if exp, _, err := certExpiry(p.CertFile); err == nil && time.Until(exp) > 30*24*time.Hour {
			continue
		}
		if _, _, err := ObtainCert(s.dir, p.Domain, p.AcmeEmail, log.Printf); err != nil {
			log.Println("renew:", err)
		}
	}
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func readBody(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(v)
}

func clientIP(r *http.Request) string {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

func (a *App) authed(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	a.smu.Lock()
	defer a.smu.Unlock()
	exp, ok := a.sessions[c.Value]
	if !ok || time.Now().After(exp) {
		delete(a.sessions, c.Value)
		return false
	}
	return true
}

// ---- subscription ----

var tokRe = regexp.MustCompile(`^[a-f0-9]{16,64}$`)

func (a *App) handleSub(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.URL.Path, "/s/")
	if !tokRe.MatchString(tok) {
		http.NotFound(w, r)
		return
	}
	var cfg map[string]any
	var c Client
	a.s.Read(func(s *Store) {
		for _, x := range s.Clients {
			if subtle.ConstantTimeCompare([]byte(x.Token), []byte(tok)) == 1 {
				c = *x
				if ok, _ := x.Active(time.Now()); ok && s.Google.Ready() {
					cfg = clientConfig(s, x)
				}
			}
		}
	})
	if c.ID == "" {
		http.NotFound(w, r)
		return
	}
	if cfg == nil {
		http.Error(w, "this account is not active", http.StatusForbidden)
		return
	}
	total := int64(0)
	if c.QuotaGB > 0 {
		total = int64(c.QuotaGB * (1 << 30))
	}
	exp := int64(0)
	if d, err := time.ParseInLocation("2006-01-02", c.Expire, time.Local); err == nil {
		exp = d.Add(24 * time.Hour).Unix()
	}
	w.Header().Set("Subscription-Userinfo", fmt.Sprintf("upload=%d; download=%d; total=%d; expire=%d", c.Up, c.Down, total, exp))
	w.Header().Set("Profile-Title", "XDPanel "+c.Name)
	w.Header().Set("Profile-Update-Interval", "12")
	writeJSON(w, 200, cfg)
}

// ---- API ----

func (a *App) handleAPI(w http.ResponseWriter, r *http.Request) {
	var base string
	a.s.Read(func(s *Store) { base = s.Panel.BasePath })
	path := strings.TrimPrefix(r.URL.Path, base+"api/")
	if path == "login" && r.Method == "POST" {
		a.login(w, r)
		return
	}
	if !a.authed(r) {
		fail(w, 401, errors.New("sign in first"))
		return
	}
	if r.Method != "GET" && r.Header.Get("X-XDP") != "1" { // simple CSRF guard: only our own page sets it
		fail(w, 403, errors.New("missing header"))
		return
	}
	parts := strings.Split(path, "/")
	switch {
	case path == "logout":
		if c, err := r.Cookie(sessionCookie); err == nil {
			a.smu.Lock()
			delete(a.sessions, c.Value)
			a.smu.Unlock()
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case path == "status":
		a.status(w, r)
	case parts[0] == "google":
		a.google(w, r, parts[1:])
	case parts[0] == "clients":
		a.clients(w, r, parts[1:])
	case path == "settings":
		a.settings(w, r)
	case path == "settings/newkeys" && r.Method == "POST":
		if _, err := os.Stat(xrayBin); err != nil {
			fail(w, 400, errors.New("install Xray first"))
			return
		}
		d, e, err := newVlessEnc()
		if err != nil {
			fail(w, 500, err)
			return
		}
		_ = a.s.Edit(func(s *Store) error { s.XD.Decryption, s.XD.Encryption = d, e; return nil })
		a.applyResp(w)
	case path == "xray/latest":
		v, err := xrayLatest(r.URL.Query().Get("now") == "1")
		writeJSON(w, 200, map[string]any{"current": xrayVersion(), "latest": v, "error": err})
	case path == "xray/install" && r.Method == "POST":
		var b struct{ Version string }
		_ = readBody(r, &b)
		var logs []string
		err := installXray(a.s.dir, b.Version, func(f string, x ...any) { logs = append(logs, fmt.Sprintf(f, x...)) })
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error(), "log": logs})
			return
		}
		_ = applyXray(a.s)
		writeJSON(w, 200, map[string]any{"ok": true, "version": xrayVersion(), "log": logs})
	case path == "xray/restart" && r.Method == "POST":
		if out, err := svc("restart", xrayUnit); err != nil {
			fail(w, 500, fmt.Errorf("%v %s", err, out))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case path == "logs":
		unit := xrayUnit
		if r.URL.Query().Get("unit") == "panel" {
			unit = panelUnit
		}
		out, _ := run(10*time.Second, "journalctl", "-u", unit, "-n", "200", "--no-pager", "-o", "short-iso")
		writeJSON(w, 200, map[string]any{"log": out})
	case path == "panel/latest":
		tag, err := githubLatest(repo)
		e := ""
		if err != nil {
			e = err.Error()
		}
		writeJSON(w, 200, map[string]any{"current": version, "latest": strings.TrimPrefix(tag, "v"), "error": e})
	case path == "panel/update" && r.Method == "POST":
		if err := selfUpdateInstall(); err != nil {
			fail(w, 500, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() { time.Sleep(time.Second); svc("restart", panelUnit) }()
	case path == "password" && r.Method == "POST":
		a.password(w, r)
	case path == "backup":
		var b []byte
		a.s.Read(func(s *Store) { b, _ = json.MarshalIndent(s, "", "  ") })
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="xdpanel-backup-`+time.Now().Format("2006-01-02")+`.json"`)
		w.Write(b)
	case path == "restore" && r.Method == "POST":
		b, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		if err := restoreBytes(a.s.dir, b); err != nil {
			fail(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() { time.Sleep(time.Second); svc("restart", panelUnit) }()
	default:
		fail(w, 404, errors.New("unknown"))
	}
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	a.smu.Lock()
	recent := []time.Time{}
	for _, t := range a.fails[ip] {
		if time.Since(t) < 5*time.Minute {
			recent = append(recent, t)
		}
	}
	a.fails[ip] = recent
	a.smu.Unlock()
	if len(recent) >= 5 {
		fail(w, 429, errors.New("too many tries, wait a few minutes"))
		return
	}
	var b struct{ User, Pass string }
	_ = readBody(r, &b)
	var p PanelCfg
	a.s.Read(func(s *Store) { p = s.Panel })
	if subtle.ConstantTimeCompare([]byte(b.User), []byte(p.User)) != 1 || bcrypt.CompareHashAndPassword([]byte(p.PassHash), []byte(b.Pass)) != nil {
		a.smu.Lock()
		a.fails[ip] = append(a.fails[ip], time.Now())
		a.smu.Unlock()
		time.Sleep(700 * time.Millisecond)
		fail(w, 401, errors.New("wrong username or password"))
		return
	}
	tok := randHex(24)
	a.smu.Lock()
	a.sessions[tok] = time.Now().Add(7 * 24 * time.Hour)
	a.smu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: p.BasePath, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: p.CertFile != "", MaxAge: 7 * 24 * 3600})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) password(w http.ResponseWriter, r *http.Request) {
	var b struct{ Old, User, New string }
	_ = readBody(r, &b)
	err := a.s.Edit(func(s *Store) error {
		if bcrypt.CompareHashAndPassword([]byte(s.Panel.PassHash), []byte(b.Old)) != nil {
			return errors.New("current password is wrong")
		}
		if u := strings.TrimSpace(b.User); u != "" {
			s.Panel.User = u
		}
		if b.New != "" {
			if len(b.New) < 8 {
				return errors.New("the new password needs at least 8 characters")
			}
			setPassword(s, b.New)
		}
		return nil
	})
	if err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) applyResp(w http.ResponseWriter) {
	if err := applyXray(a.s); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) status(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	now := time.Now()
	a.s.Read(func(s *Store) {
		g := s.Google
		active, up, down := 0, int64(0), int64(0)
		for _, c := range s.Clients {
			if ok, _ := c.Active(now); ok {
				active++
			}
			up += c.Up
			down += c.Down
		}
		out["google"] = map[string]any{
			"clientId": g.ClientID, "hasSecret": g.ClientSecret != "", "signedIn": g.RefreshToken != "",
			"folderId": g.FolderID, "folderName": g.FolderName, "account": g.Account,
			"lastTest": g.LastTest, "lastTestOk": g.LastTestOK, "ready": g.Ready(),
			"redirect": redirectURI,
		}
		out["clients"] = len(s.Clients)
		out["active"] = active
		out["up"], out["down"] = up, down
		out["panelUrl"] = panelURL(s.Panel)
		out["user"] = s.Panel.User
		out["keys"] = s.XD.Decryption != ""
	})
	out["version"] = version
	out["xray"] = map[string]any{"version": xrayVersion(), "state": unitState(xrayUnit), "installed": fileExists(xrayBin)}
	out["sys"] = sysInfo()
	writeJSON(w, 200, out)
}

func (a *App) google(w http.ResponseWriter, r *http.Request, p []string) {
	what := strings.Join(p, "/")
	switch {
	case what == "client" && r.Method == "POST":
		var b struct{ ClientID, ClientSecret string }
		_ = readBody(r, &b)
		b.ClientID, b.ClientSecret = strings.TrimSpace(b.ClientID), strings.TrimSpace(b.ClientSecret)
		if b.ClientID == "" {
			fail(w, 400, errors.New("client ID is empty"))
			return
		}
		_ = a.s.Edit(func(s *Store) error {
			if s.Google.ClientID != b.ClientID {
				s.Google.RefreshToken = "" // a token belongs to its client
			}
			s.Google.ClientID = b.ClientID
			if b.ClientSecret != "" {
				s.Google.ClientSecret = b.ClientSecret
			}
			return nil
		})
		writeJSON(w, 200, map[string]any{"ok": true})
	case what == "authurl":
		var id string
		a.s.Read(func(s *Store) { id = s.Google.ClientID })
		if id == "" {
			fail(w, 400, errors.New("save the client ID first"))
			return
		}
		writeJSON(w, 200, map[string]any{"url": authURL(id)})
	case what == "code" && r.Method == "POST":
		var b struct{ Pasted string }
		_ = readBody(r, &b)
		var g GoogleCfg
		a.s.Read(func(s *Store) { g = s.Google })
		tok, err := exchangeCode(g.ClientID, g.ClientSecret, b.Pasted)
		if err != nil {
			fail(w, 400, err)
			return
		}
		_ = a.s.Edit(func(s *Store) error { s.Google.RefreshToken = tok; return nil })
		a.signedIn(w)
	case what == "token" && r.Method == "POST":
		var b struct{ RefreshToken string }
		_ = readBody(r, &b)
		if strings.TrimSpace(b.RefreshToken) == "" {
			fail(w, 400, errors.New("empty token"))
			return
		}
		_ = a.s.Edit(func(s *Store) error { s.Google.RefreshToken = strings.TrimSpace(b.RefreshToken); return nil })
		a.signedIn(w)
	case what == "device" && r.Method == "POST":
		var g GoogleCfg
		a.s.Read(func(s *Store) { g = s.Google })
		if g.ClientID == "" {
			fail(w, 400, errors.New("save the client ID first"))
			return
		}
		if err := startDevice(a.s, g.ClientID, g.ClientSecret); err != nil {
			fail(w, 400, err)
			return
		}
		writeJSON(w, 200, device.snapshot())
	case what == "device":
		writeJSON(w, 200, device.snapshot())
	case what == "folder" && r.Method == "POST":
		var b struct{ FolderID, Name string }
		_ = readBody(r, &b)
		var g GoogleCfg
		a.s.Read(func(s *Store) { g = s.Google })
		id, name := strings.TrimSpace(b.FolderID), strings.TrimSpace(b.Name)
		if id == "" {
			if name == "" {
				name = "xdpanel-" + randHex(3)
			}
			var err error
			if id, err = createFolder(g, name); err != nil {
				fail(w, 400, err)
				return
			}
		}
		_ = a.s.Edit(func(s *Store) error { s.Google.FolderID, s.Google.FolderName = id, name; return nil })
		runDriveTest(a.s)
		a.applyResp(w)
	case what == "test" && r.Method == "POST":
		if err := runDriveTest(a.s); err != nil {
			fail(w, 400, err)
			return
		}
		a.applyResp(w)
	case what == "forget" && r.Method == "POST":
		_ = a.s.Edit(func(s *Store) error { s.Google = GoogleCfg{}; return nil })
		a.applyResp(w)
	default:
		fail(w, 404, errors.New("unknown"))
	}
}

func (a *App) signedIn(w http.ResponseWriter) {
	if err := afterSignIn(a.s); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

type clientView struct {
	Client
	Active bool   `json:"active"`
	Why    string `json:"why"`
	SubURL string `json:"subUrl"`
}

func (a *App) clients(w http.ResponseWriter, r *http.Request, p []string) {
	id := ""
	if len(p) > 0 {
		id = p[0]
	}
	sub := ""
	if len(p) > 1 {
		sub = p[1]
	}
	switch {
	case id == "" && r.Method == "GET":
		list := []clientView{}
		now := time.Now()
		a.s.Read(func(s *Store) {
			for _, c := range s.Clients {
				ok, why := c.Active(now)
				list = append(list, clientView{*c, ok, why, subURL(s.Panel, c.Token)})
			}
		})
		sort.SliceStable(list, func(i, j int) bool { return list[i].Created > list[j].Created })
		writeJSON(w, 200, list)
	case id == "" && r.Method == "POST":
		var b Client
		_ = readBody(r, &b)
		b.Name = strings.TrimSpace(b.Name)
		if b.Name == "" {
			fail(w, 400, errors.New("name is empty"))
			return
		}
		if err := checkClient(&b); err != nil {
			fail(w, 400, err)
			return
		}
		c := &Client{ID: newUUID(), Name: b.Name, Token: randHex(16), Enabled: true, QuotaGB: b.QuotaGB, Expire: b.Expire, Note: b.Note, Created: time.Now().Unix()}
		_ = a.s.Edit(func(s *Store) error { s.Clients = append(s.Clients, c); return nil })
		a.applyResp(w)
	case id != "" && sub == "" && r.Method == "PUT":
		var b Client
		_ = readBody(r, &b)
		if err := checkClient(&b); err != nil {
			fail(w, 400, err)
			return
		}
		err := a.s.Edit(func(s *Store) error {
			c := s.client(id)
			if c == nil {
				return errors.New("no such client")
			}
			if n := strings.TrimSpace(b.Name); n != "" {
				c.Name = n
			}
			c.QuotaGB, c.Expire, c.Note, c.Enabled = b.QuotaGB, b.Expire, b.Note, b.Enabled
			return nil
		})
		if err != nil {
			fail(w, 400, err)
			return
		}
		a.applyResp(w)
	case id != "" && sub == "" && r.Method == "DELETE":
		_ = a.s.Edit(func(s *Store) error {
			out := s.Clients[:0]
			for _, c := range s.Clients {
				if c.ID != id {
					out = append(out, c)
				}
			}
			s.Clients = out
			return nil
		})
		a.applyResp(w)
	case sub == "reset" && r.Method == "POST":
		_ = a.s.Edit(func(s *Store) error {
			if c := s.client(id); c != nil {
				c.Up, c.Down = 0, 0
			}
			return nil
		})
		a.applyResp(w)
	case sub == "newlink" && r.Method == "POST":
		_ = a.s.Edit(func(s *Store) error {
			if c := s.client(id); c != nil {
				c.Token = randHex(16)
			}
			return nil
		})
		writeJSON(w, 200, map[string]any{"ok": true})
	case sub == "config" || sub == "qr":
		var cfg map[string]any
		var name, su string
		a.s.Read(func(s *Store) {
			if c := s.client(id); c != nil {
				name, su = c.Name, subURL(s.Panel, c.Token)
				if s.Google.Ready() && s.XD.Encryption != "" {
					cfg = clientConfig(s, c)
				}
			}
		})
		if cfg == nil {
			fail(w, 400, errors.New("finish the Google Drive setup first"))
			return
		}
		if sub == "config" {
			b, _ := json.MarshalIndent(cfg, "", "  ")
			if r.URL.Query().Get("dl") == "1" {
				w.Header().Set("Content-Disposition", `attachment; filename="xdpanel-`+safeName(name)+`.json"`)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write(b)
			return
		}
		text := su
		if r.URL.Query().Get("what") == "config" {
			b, _ := json.Marshal(cfg)
			text = string(b)
		}
		png, err := qrcode.Encode(text, qrcode.Low, 512)
		if err != nil {
			fail(w, 400, fmt.Errorf("too long for a QR code (%d bytes); use the file or the link", len(text)))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	default:
		fail(w, 404, errors.New("unknown"))
	}
}

func checkClient(b *Client) error {
	b.Expire = strings.TrimSpace(asciiDigits(b.Expire))
	if b.Expire != "" {
		if _, err := time.Parse("2006-01-02", b.Expire); err != nil {
			return errors.New("date must look like 2027-01-31")
		}
	}
	if b.QuotaGB < 0 {
		return errors.New("quota cannot be negative")
	}
	return nil
}

var unsafeRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(s string) string {
	s = unsafeRe.ReplaceAllString(s, "_")
	if s == "" || s == "_" {
		return "client"
	}
	return s
}

func (a *App) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		var out map[string]any
		a.s.Read(func(s *Store) {
			x := s.XD
			out = map[string]any{
				"segmentBytes": x.SegmentBytes, "flushIntervalMs": x.FlushMs, "pollIntervalMs": x.PollMs,
				"maxPollIntervalMs": x.MaxPollMs, "sessionTtlSeconds": x.SessionTTL, "concurrency": x.Concurrency,
				"eagerWindowMs": x.EagerMs, "frontAddress": x.FrontAddress, "frontSni": x.FrontSNI, "logLevel": logLevel(s),
				"socksPort": x.SocksPort, "publicHost": s.Panel.PublicHost, "encryption": x.Encryption != "",
			}
		})
		writeJSON(w, 200, out)
		return
	}
	var b map[string]any
	if err := readBody(r, &b); err != nil {
		fail(w, 400, err)
		return
	}
	num := func(k string) (int, error) {
		v, ok := b[k]
		if !ok || v == nil || v == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(strings.TrimSpace(asciiDigits(fmt.Sprint(v))))
		if err != nil || n < 0 {
			return 0, fmt.Errorf("%s must be a whole number", k)
		}
		return n, nil
	}
	var x XDCfg
	var err error
	for k, dst := range map[string]*int{"segmentBytes": &x.SegmentBytes, "flushIntervalMs": &x.FlushMs, "pollIntervalMs": &x.PollMs,
		"maxPollIntervalMs": &x.MaxPollMs, "sessionTtlSeconds": &x.SessionTTL, "concurrency": &x.Concurrency,
		"eagerWindowMs": &x.EagerMs, "socksPort": &x.SocksPort} {
		if *dst, err = num(k); err != nil {
			fail(w, 400, err)
			return
		}
	}
	if x.Concurrency > 256 || x.SocksPort > 65534 || x.SegmentBytes > 16<<20 {
		fail(w, 400, errors.New("a value is too large"))
		return
	}
	str := func(k string) string { v, _ := b[k].(string); return strings.TrimSpace(v) }
	_ = a.s.Edit(func(s *Store) error {
		x.Decryption, x.Encryption, x.ApiPort = s.XD.Decryption, s.XD.Encryption, s.XD.ApiPort
		x.FrontAddress, x.FrontSNI = str("frontAddress"), str("frontSni")
		if lv := str("logLevel"); logLevels[lv] {
			x.LogLevel = lv
		}
		s.XD = x
		if h := str("publicHost"); h != "" {
			s.Panel.PublicHost = h
		}
		return nil
	})
	a.applyResp(w)
}

// restoreBytes checks a backup and writes it as state.json.
func restoreBytes(dir string, b []byte) error {
	n := &Store{}
	if err := json.Unmarshal(b, n); err != nil {
		return errors.New("not an XDPanel backup: " + err.Error())
	}
	if n.Panel.User == "" || n.Panel.PassHash == "" || n.Panel.Listen == "" {
		return errors.New("not an XDPanel backup (no panel login inside)")
	}
	if n.Panel.CertFile != "" && !fileExists(n.Panel.CertFile) {
		n.Panel.CertFile, n.Panel.KeyFile, n.Panel.Managed = "", "", false // that certificate is on the old server
	}
	if net.ParseIP(n.Panel.PublicHost) != nil { // the old server's address
		if ip := publicIP(); ip != "" {
			n.Panel.PublicHost = ip
		}
	}
	n.dir = dir
	_ = os.MkdirAll(dir, 0o700)
	return n.saveLocked()
}
