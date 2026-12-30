package main

// SSH (terminal) menu, laid out like XRay One's. The installer asks nothing;
// everything about the panel is changed here or in the web panel.

import (
	"bufio"
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"
)

var stdin = bufio.NewReader(os.Stdin)

const (
	cReset = "\033[0m"
	cBold  = "\033[1m"
	cDim   = "\033[2m"
	cRed   = "\033[31m"
	cGreen = "\033[32m"
	cYel   = "\033[33m"
	cCyan  = "\033[36m"
)

func bold(s string) string { return cBold + s + cReset }
func dim(s string) string  { return cDim + s + cReset }
func clearScreen()         { fmt.Print("\033[H\033[2J") }

func dot(ok bool, label string) string {
	if ok {
		return cGreen + "● " + label + cReset
	}
	return cRed + "● " + label + cReset
}

func prompt(q, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", q, def)
	} else {
		fmt.Printf("%s: ", q)
	}
	s, _ := stdin.ReadString('\n')
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	return s
}

func yes(q string) bool {
	a := strings.ToLower(prompt(q+" (y/N)", ""))
	return a == "y" || a == "yes"
}

func readSecret(q string) string {
	fmt.Print(q + ": ")
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, _ := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		return string(b)
	}
	s, _ := stdin.ReadString('\n')
	return strings.TrimSpace(s)
}

func pause() {
	fmt.Print(dim("\n  Press Enter to go back to the menu "))
	_, _ = stdin.ReadString('\n')
}

func randPassword(n int) string {
	const chars = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	_, _ = crand.Read(b)
	for i := range b {
		b[i] = chars[int(b[i])%len(chars)]
	}
	return string(b)
}

// asciiDigits turns Persian and Arabic digits into plain ones.
func asciiDigits(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '۰' && r <= '۹':
			return '0' + (r - '۰')
		case r >= '٠' && r <= '٩':
			return '0' + (r - '٠')
		case r == '٫':
			return '.'
		}
		return r
	}, s)
}

// otherPanelPorts: ports another panel on this server (XRay One) is set to
// use even while it is stopped, so XDPanel never takes them.
func otherPanelPorts() map[int]bool {
	used := map[int]bool{}
	b, err := os.ReadFile("/etc/xray-one/panel.json")
	if err != nil {
		return used
	}
	s := string(b)
	for _, key := range []string{`"listen"`, `"subListen"`} {
		if i := strings.Index(s, key); i >= 0 {
			rest := s[i+len(key):]
			if j := strings.Index(rest, `"`); j >= 0 {
				rest = rest[j+1:]
				if k := strings.Index(rest, `"`); k >= 0 {
					if _, p, err := net.SplitHostPort(rest[:k]); err == nil {
						n, _ := strconv.Atoi(p)
						used[n] = true
					}
				}
			}
		}
	}
	return used
}

func suggestPort() int {
	avoid := otherPanelPorts()
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	for i := 0; i < 300; i++ {
		p := 20000 + r.Intn(40000)
		if !avoid[p] && portFree(p) {
			return p
		}
	}
	return 0
}

func freeLocalPort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 10085
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// publicIP: IPv4 first (most users in Iran cannot reach IPv6).
func publicIP() string {
	if ip := lookupPublicIP("tcp4"); ip != "" {
		return ip
	}
	return lookupPublicIP("tcp")
}

func lookupPublicIP(network string) string {
	d := &net.Dialer{Timeout: 5 * time.Second}
	c := &http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) { return d.DialContext(ctx, network, addr) },
	}}
	for _, u := range []string{"https://api.ipify.org", "https://ipv4.icanhazip.com", "https://ifconfig.me/ip", "https://icanhazip.com"} {
		resp, err := c.Get(u)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
		resp.Body.Close()
		ip := net.ParseIP(strings.TrimSpace(string(b)))
		if ip == nil || resp.StatusCode != 200 || (network == "tcp4" && ip.To4() == nil) {
			continue
		}
		return ip.String()
	}
	return ""
}

func setPassword(s *Store, pass string) {
	h, _ := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	s.Panel.PassHash = string(h)
}

// initDefaults: first run makes admin + a random password, a free random
// port and a secret path, and prints them once.
func initDefaults(dir string, verbose bool) {
	s, err := OpenStore(dir)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	if s.Panel.User != "" && s.Panel.PassHash != "" {
		if verbose {
			fmt.Println("Existing settings kept.")
		}
		return
	}
	pass := randPassword(12)
	ip := publicIP()
	_ = s.Edit(func(s *Store) error {
		s.Panel.User = "admin"
		setPassword(s, pass)
		s.Panel.Listen = fmt.Sprintf("0.0.0.0:%d", suggestPort())
		s.Panel.BasePath = "/" + randHex(6) + "/"
		if s.Panel.PublicHost == "" {
			s.Panel.PublicHost = ip
		}
		if s.XD.ApiPort == 0 {
			s.XD.ApiPort = freeLocalPort()
		}
		return nil
	})
	if !verbose {
		return
	}
	fmt.Println()
	fmt.Println("  XDPanel is ready")
	fmt.Println("  ─────────────────────────────────────────")
	fmt.Println("  URL:      " + panelURL(s.Panel))
	fmt.Println("  Username: admin")
	fmt.Println("  Password: " + pass)
	fmt.Println("  ─────────────────────────────────────────")
	fmt.Println("  Save the password now. Change it any time with: xdpanel")
	fmt.Println()
}

func restartPanel() {
	if _, err := exec.LookPath("systemctl"); err == nil {
		svc("restart", panelUnit)
		fmt.Println("Panel restarted.")
	}
}

func saveAndRestart(s *Store) {
	if err := s.Save(); err != nil {
		fmt.Println("Save failed:", err)
		return
	}
	fmt.Println("Saved.")
	restartPanel()
}

func runMenu(dir string) {
	initDefaults(dir, false)
	for {
		s, err := OpenStore(dir)
		if err != nil {
			fmt.Println(err)
			return
		}
		drawMenu(s)
		choice := asciiDigits(prompt("  "+bold("›")+" Choose", ""))
		fmt.Println()
		switch choice {
		case "0", "q", "exit":
			return
		case "1":
			u := prompt("Username", s.Panel.User)
			p := readSecret("New password (empty = keep)")
			if p != "" {
				if len(p) < 8 || readSecret("Repeat password") != p {
					fmt.Println("Passwords do not match or are shorter than 8 characters.")
					pause()
					continue
				}
				setPassword(s, p)
			}
			s.Panel.User = u
			saveAndRestart(s)
		case "2":
			cur := strings.TrimPrefix(portOf(s.Panel.Listen), ":")
			v := asciiDigits(prompt("Panel port (r = random free port)", cur))
			n := 0
			if v == "r" {
				n = suggestPort()
			} else {
				n, _ = strconv.Atoi(v)
			}
			if n < 1 || n > 65535 {
				fmt.Println("Invalid port.")
			} else if strconv.Itoa(n) != cur && (!portFreeTCP(n) || otherPanelPorts()[n]) {
				fmt.Println("That port is in use (maybe by XRay One or another program).")
			} else {
				host := "0.0.0.0"
				if h, _, err := net.SplitHostPort(s.Panel.Listen); err == nil && h != "" {
					host = h
				}
				s.Panel.Listen = net.JoinHostPort(host, strconv.Itoa(n))
				saveAndRestart(s)
				fmt.Println("New address:", panelURL(s.Panel))
				fmt.Println("Open this port in the firewall if you use one.")
			}
		case "3":
			v := prompt("Secret path (letters/digits; r = random, / = none)", strings.Trim(s.Panel.BasePath, "/"))
			if v == "r" {
				v = randHex(6)
			}
			s.Panel.BasePath = normBase(v)
			saveAndRestart(s)
			fmt.Println("New address:", panelURL(s.Panel))
		case "4":
			sslMenu(dir, s)
		case "5":
			v := prompt("Address for links (IP or domain; a = detect IP)", s.Panel.PublicHost)
			if v == "a" {
				v = publicIP()
			}
			s.Panel.PublicHost = strings.TrimSpace(v)
			saveAndRestart(s)
		case "6":
			xrayMenu(dir)
		case "7":
			svc("restart", xrayUnit)
			restartPanel()
			fmt.Println("Xray restarted.")
		case "8":
			which := prompt("Logs of: 1) Xray  2) panel", "1")
			unit := xrayUnit
			if which == "2" {
				unit = panelUnit
			}
			out, _ := run(10*time.Second, "journalctl", "-u", unit, "-n", "60", "--no-pager", "-o", "short-iso")
			fmt.Println(out)
		case "9":
			fmt.Println("Current:", version)
			if tag, err := githubLatest(repo); err == nil {
				fmt.Println("Latest: ", strings.TrimPrefix(tag, "v"))
			}
			if yes("Update XDPanel now") {
				if err := selfUpdate(); err != nil {
					fmt.Println("Update failed:", err)
				}
			}
		case "10":
			backupMenu(dir)
		case "11":
			uninstall(dir)
			return
		default:
			continue
		}
		pause()
	}
}

func drawMenu(s *Store) {
	clearScreen()
	panelState := unitState(panelUnit)
	xs := unitState(xrayUnit)
	xv := xrayVersion()
	w := 54
	title := "XDPanel · XDRIVE over Google Drive"
	ver := "v" + version
	pad := w - 2 - len([]rune(title)) - len(ver)
	if pad < 1 {
		pad = 1
	}
	fmt.Println()
	fmt.Println("  " + dim("╭"+strings.Repeat("─", w)+"╮"))
	fmt.Println("  " + dim("│") + " " + cCyan + cBold + title + cReset + strings.Repeat(" ", pad) + dim(ver) + " " + dim("│"))
	fmt.Println("  " + dim("╰"+strings.Repeat("─", w)+"╯"))
	row := func(k, v string) { fmt.Printf("   %s%-8s%s %s\n", cDim, k, cReset, v) }
	row("Panel", cBold+panelURL(s.Panel)+cReset+"  "+dot(panelState == "active", panelState))
	row("User", s.Panel.User)
	ssl := "off (http)"
	if s.Panel.CertFile != "" {
		ssl = s.Panel.Domain
		if exp, _, err := certExpiry(s.Panel.CertFile); err == nil {
			ssl += ", expires " + exp.Format("2006-01-02")
		}
	}
	row("SSL", ssl)
	if xv == "" {
		row("Xray", cYel+"not installed: option 6"+cReset)
	} else {
		row("Xray", xv+"  "+dot(xs == "active", xs)+dim("  (clients need the same version)"))
	}
	g := s.Google
	switch {
	case g.Ready():
		acc := g.Account
		if acc == "" {
			acc = "signed in"
		}
		row("Drive", acc+" · "+g.FolderName+"  "+dot(g.LastTestOK, map[bool]string{true: "ok", false: "check in panel"}[g.LastTestOK]))
	default:
		row("Drive", cYel+"not set up: open the panel link"+cReset)
	}
	act := 0
	for _, c := range s.Clients {
		if ok, _ := c.Active(time.Now()); ok {
			act++
		}
	}
	row("Clients", fmt.Sprintf("%d (%d active)", len(s.Clients), act))
	section := func(name string) {
		fmt.Println()
		fmt.Println("   " + cDim + cBold + name + cReset + " " + dim(strings.Repeat("─", w-len(name))))
	}
	item := func(n, label string) { fmt.Printf("   %s%3s%s  %s %s\n", cCyan+cBold, n, cReset, dim("│"), label) }
	section("PANEL")
	item("1", "Username / password")
	item("2", "Panel port")
	item("3", "Secret path")
	item("4", "SSL certificate")
	item("5", "Address for links (IP / domain)")
	section("SYSTEM")
	item("6", "Install / update Xray")
	item("7", "Restart Xray and panel")
	item("8", "Logs")
	item("9", "Update XDPanel")
	item("10", "Backup / restore (moving to a new server)")
	item("11", cRed+"Uninstall XDPanel"+cReset)
	fmt.Println()
	item("0", dim("Exit"))
	fmt.Println()
}

func xrayMenu(dir string) {
	cur := xrayVersion()
	latest, err := xrayLatest(true)
	if cur != "" {
		fmt.Println("Installed:", cur)
	}
	if latest != "" {
		fmt.Println("Latest:   ", latest)
	} else if err != "" {
		fmt.Println("Could not ask GitHub:", err)
	}
	fmt.Println(cYel + "Clients must run the same Xray version as this server (v2rayNG / v2rayN / Hiddify)." + cReset)
	v := prompt("Version to install (Enter = latest, or e.g. 26.12.22, 0 = back)", "")
	if v == "0" {
		return
	}
	if e := installXray(dir, v, func(f string, a ...any) { fmt.Printf("  "+f+"\n", a...) }); e != nil {
		fmt.Println("Failed:", e)
		return
	}
	if s, e := OpenStore(dir); e == nil {
		if e := applyXray(s); e != nil {
			fmt.Println(e)
		}
	}
}

func sslMenu(dir string, s *Store) {
	found := FindCerts(dir)
	fmt.Println("  SSL for the panel and subscription links")
	fmt.Println("   1) Get a new certificate from Let's Encrypt (needs a domain pointing here and port 80)")
	if len(found) > 0 {
		fmt.Println("   2) Use a certificate already on this server:")
		for i, f := range found {
			fmt.Printf("        %c) %s  [%s, expires %s]\n", 'a'+i, f.Domain, f.Source, f.Expires.Format("2006-01-02"))
		}
	}
	fmt.Println("   3) Turn SSL off")
	fmt.Println("   0) Back")
	switch asciiDigits(prompt("Choose", "")) {
	case "1":
		dom := strings.ToLower(prompt("Domain", s.Panel.Domain))
		if dom == "" {
			return
		}
		email := prompt("Email for Let's Encrypt notices (optional)", s.Panel.AcmeEmail)
		if !portFree(80) {
			out, _ := run(5*time.Second, "ss", "-ltnp", "sport = :80")
			fmt.Println("Port 80 is busy:\n" + out)
			fmt.Println("Stop that program for a minute and try again.")
			return
		}
		cf, kf, err := ObtainCert(dir, dom, email, func(f string, a ...any) { fmt.Printf("  "+f+"\n", a...) })
		if err != nil {
			fmt.Println("Could not get a certificate:", err)
			return
		}
		s.Panel.Domain, s.Panel.AcmeEmail, s.Panel.CertFile, s.Panel.KeyFile, s.Panel.Managed = dom, email, cf, kf, true
		fmt.Println("Done. The panel renews it automatically before it expires.")
		saveAndRestart(s)
	case "2":
		if len(found) == 0 {
			return
		}
		ch := prompt("Which one (a, b, …)", "a")
		i := int(ch[0] - 'a')
		if i < 0 || i >= len(found) {
			fmt.Println("Invalid choice.")
			return
		}
		f := found[i]
		s.Panel.Domain, s.Panel.CertFile, s.Panel.KeyFile, s.Panel.Managed = f.Domain, f.CertFile, f.KeyFile, f.Source == "xdpanel"
		fmt.Printf("Using %s. When %s renews it, the panel picks up the new file by itself.\n", f.Domain, f.Source)
		saveAndRestart(s)
	case "3":
		s.Panel.CertFile, s.Panel.KeyFile, s.Panel.Managed = "", "", false
		saveAndRestart(s)
	}
}

// ---- backup ----

func cliBackup(dir, file string) error {
	b, err := os.ReadFile(statePath(dir))
	if err != nil {
		return err
	}
	if file == "" {
		file = "/root/xdpanel-backup-" + time.Now().Format("2006-01-02-150405") + ".json"
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		return err
	}
	fmt.Println("Backup saved:", file)
	fmt.Println("It holds the panel login, Google Drive keys and all clients: keep it private.")
	return nil
}

func cliRestore(dir, file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := restoreBytes(dir, b); err != nil {
		return err
	}
	s, err := OpenStore(dir)
	if err != nil {
		return err
	}
	if err := applyXray(s); err != nil {
		fmt.Println("Xray:", err)
	}
	restartPanel()
	fmt.Println("Restored. Panel:", panelURL(s.Panel))
	return nil
}

func backupMenu(dir string) {
	fmt.Println("   1) Make a backup file")
	fmt.Println("   2) Restore from a backup file")
	fmt.Println("   0) Back")
	switch asciiDigits(prompt("Choose", "")) {
	case "1":
		if err := cliBackup(dir, ""); err != nil {
			fmt.Println(err)
		}
	case "2":
		files, _ := filepath.Glob("/root/xdpanel-backup-*.json")
		def := ""
		if len(files) > 0 {
			def = files[len(files)-1]
		}
		f := prompt("Backup file path", def)
		if f == "" {
			return
		}
		if !yes("This replaces the current panel settings and clients. Continue") {
			return
		}
		if err := cliRestore(dir, f); err != nil {
			fmt.Println("Restore failed:", err)
		}
	}
}

// ---- self update / uninstall ----

func selfUpdate() error {
	if err := selfUpdateInstall(); err != nil {
		return err
	}
	restartPanel()
	return nil
}

func selfUpdateInstall() error {
	name := "xdpanel-linux-" + runtime.GOARCH
	base := "https://github.com/" + repo + "/releases/latest/download/"
	fmt.Println("Downloading", name, "…")
	bin, err := httpGet(base+name, 100<<20)
	if err != nil {
		return err
	}
	sums, err := httpGet(base+"SHA256SUMS", 1<<16)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(bin)
	if !strings.Contains(string(sums), hex.EncodeToString(sum[:])+"  "+name) {
		return errors.New("checksum mismatch, update cancelled")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	tmp := exe + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, exe); err != nil {
		return err
	}
	out, _ := run(5*time.Second, exe, "version")
	fmt.Println("Installed:", out)
	return nil
}

func uninstall(dir string) {
	fmt.Println("This removes XDPanel, its own Xray and both services (xdpanel, xdpanel-xray).")
	fmt.Println("Any other Xray or panel on this server (for example XRay One) is not touched.")
	if !yes("Uninstall XDPanel?") {
		return
	}
	svc("disable", "--now", xrayUnit)
	svc("disable", "--now", panelUnit)
	os.Remove("/etc/systemd/system/" + xrayUnit + ".service")
	os.Remove("/etc/systemd/system/" + panelUnit + ".service")
	svc("daemon-reload")
	os.RemoveAll(xrayDir)
	if yes("Also delete panel data (" + dir + ": login, Google Drive keys, clients, certificates)?") {
		os.RemoveAll(dir)
	}
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe)
	}
	fmt.Println("XDPanel removed. The files in your Google Drive folder stay; delete them there if you like.")
}
