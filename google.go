package main

// Google sign-in for Google Drive, three ways:
//   1. Desktop OAuth client: open the sign-in link, then paste the address
//      the browser ends on (http://127.0.0.1:8085/?code=...; the page itself
//      does not load, only its address matters).
//   2. "TVs and Limited Input devices" OAuth client: device code.
//   3. Paste a refresh token made elsewhere.
// Scope is drive.file: Xray only sees files and folders this app made.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	driveScope  = "https://www.googleapis.com/auth/drive.file"
	redirectURI = "http://127.0.0.1:8085/"
	tokenURL    = "https://oauth2.googleapis.com/token"
)

var gHTTP = &http.Client{Timeout: 30 * time.Second}

type gErr struct {
	Error string `json:"error"`
	Desc  string `json:"error_description"`
}

func postForm(u string, v url.Values, out any) error {
	resp, err := gHTTP.PostForm(u, v)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != 200 {
		var e gErr
		_ = json.Unmarshal(b, &e)
		if e.Error != "" {
			return errors.New(strings.TrimSpace(e.Error + ": " + e.Desc))
		}
		return fmt.Errorf("Google answered %s", resp.Status)
	}
	return json.Unmarshal(b, out)
}

func authURL(clientID string) string {
	v := url.Values{
		"client_id":     {clientID},
		"redirect_uri":  {redirectURI},
		"response_type": {"code"},
		"scope":         {driveScope},
		"access_type":   {"offline"},
		"prompt":        {"consent"},
	}
	return "https://accounts.google.com/o/oauth2/v2/auth?" + v.Encode()
}

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
}

// exchangeCode takes the pasted address (or the bare code).
func exchangeCode(clientID, secret, pasted string) (string, error) {
	code := strings.TrimSpace(pasted)
	if u, err := url.Parse(code); err == nil && u.RawQuery != "" {
		q := u.Query()
		if e := q.Get("error"); e != "" {
			return "", errors.New("Google: " + e)
		}
		code = q.Get("code")
	}
	if code == "" {
		return "", errors.New("no code found in what you pasted")
	}
	var t tokenResp
	err := postForm(tokenURL, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {clientID}, "client_secret": {secret}, "redirect_uri": {redirectURI},
	}, &t)
	if err != nil {
		return "", err
	}
	if t.RefreshToken == "" {
		return "", errors.New("Google gave no refresh token; remove this app's access in your Google account and try again")
	}
	return t.RefreshToken, nil
}

func accessToken(g GoogleCfg) (string, error) {
	var t tokenResp
	err := postForm(tokenURL, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {g.RefreshToken},
		"client_id": {g.ClientID}, "client_secret": {g.ClientSecret},
	}, &t)
	if err != nil {
		return "", err
	}
	return t.AccessToken, nil
}

// ---- device code ----

type deviceFlow struct {
	mu         sync.Mutex
	UserCode   string `json:"userCode"`
	VerifyURL  string `json:"verifyUrl"`
	State      string `json:"state"` // waiting | done | error
	Err        string `json:"error,omitempty"`
	expires    time.Time
	deviceCode string
	interval   int
}

var device = &deviceFlow{}

func (d *deviceFlow) snapshot() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return map[string]any{"userCode": d.UserCode, "verifyUrl": d.VerifyURL, "state": d.State, "error": d.Err}
}

func startDevice(s *Store, clientID, secret string) error {
	var r struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		VerifyURL  string `json:"verification_url"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
	}
	if err := postForm("https://oauth2.googleapis.com/device/code", url.Values{"client_id": {clientID}, "scope": {driveScope}}, &r); err != nil {
		return err
	}
	device.mu.Lock()
	device.UserCode, device.VerifyURL, device.State, device.Err = r.UserCode, r.VerifyURL, "waiting", ""
	device.deviceCode, device.interval = r.DeviceCode, max(r.Interval, 5)
	device.expires = time.Now().Add(time.Duration(r.ExpiresIn) * time.Second)
	code, iv, exp := device.deviceCode, device.interval, device.expires
	device.mu.Unlock()
	go func() {
		for time.Now().Before(exp) {
			time.Sleep(time.Duration(iv) * time.Second)
			device.mu.Lock()
			stale := device.deviceCode != code
			device.mu.Unlock()
			if stale {
				return
			}
			var t tokenResp
			err := postForm(tokenURL, url.Values{
				"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {code},
				"client_id": {clientID}, "client_secret": {secret},
			}, &t)
			if err != nil {
				msg := err.Error()
				if strings.HasPrefix(msg, "authorization_pending") {
					continue
				}
				if strings.HasPrefix(msg, "slow_down") {
					iv += 5
					continue
				}
				device.mu.Lock()
				device.State, device.Err = "error", msg
				device.mu.Unlock()
				return
			}
			_ = s.Edit(func(s *Store) error {
				s.Google.ClientID, s.Google.ClientSecret, s.Google.RefreshToken = clientID, secret, t.RefreshToken
				return nil
			})
			afterSignIn(s)
			device.mu.Lock()
			device.State = "done"
			device.mu.Unlock()
			return
		}
		device.mu.Lock()
		if device.deviceCode == code && device.State == "waiting" {
			device.State, device.Err = "error", "the code expired; start again"
		}
		device.mu.Unlock()
	}()
	return nil
}

// ---- Drive ----

func driveDo(tok, method, u string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, u, rd)
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := gHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Error.Message != "" {
			return errors.New("Google Drive: " + e.Error.Message)
		}
		return fmt.Errorf("Google Drive answered %s", resp.Status)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func createFolder(g GoogleCfg, name string) (string, error) {
	tok, err := accessToken(g)
	if err != nil {
		return "", err
	}
	var f struct {
		ID string `json:"id"`
	}
	err = driveDo(tok, "POST", "https://www.googleapis.com/drive/v3/files?fields=id",
		map[string]any{"name": name, "mimeType": "application/vnd.google-apps.folder"}, &f)
	return f.ID, err
}

// testDrive: the token works and the folder is reachable and not in the bin.
func testDrive(g GoogleCfg) (account string, err error) {
	tok, err := accessToken(g)
	if err != nil {
		return "", fmt.Errorf("sign-in: %w", err)
	}
	var ab struct {
		User struct {
			Email string `json:"emailAddress"`
		} `json:"user"`
	}
	_ = driveDo(tok, "GET", "https://www.googleapis.com/drive/v3/about?fields=user(emailAddress)", nil, &ab)
	if g.FolderID == "" {
		return ab.User.Email, errors.New("no folder yet")
	}
	var f struct {
		Trashed bool `json:"trashed"`
	}
	if err := driveDo(tok, "GET", "https://www.googleapis.com/drive/v3/files/"+url.PathEscape(g.FolderID)+"?fields=id,trashed", nil, &f); err != nil {
		return ab.User.Email, fmt.Errorf("folder: %w", err)
	}
	if f.Trashed {
		return ab.User.Email, errors.New("the folder is in the Drive bin")
	}
	return ab.User.Email, nil
}

// afterSignIn: make the folder when there is none, test, and start Xray.
func afterSignIn(s *Store) error {
	var g GoogleCfg
	s.Read(func(s *Store) { g = s.Google })
	if g.FolderID == "" {
		name := "xdpanel-" + randHex(3)
		id, err := createFolder(g, name)
		if err != nil {
			return err
		}
		g.FolderID, g.FolderName = id, name
		_ = s.Edit(func(s *Store) error { s.Google.FolderID, s.Google.FolderName = id, name; return nil })
	}
	runDriveTest(s)
	return applyXray(s)
}

func runDriveTest(s *Store) error {
	var g GoogleCfg
	s.Read(func(s *Store) { g = s.Google })
	acc, err := testDrive(g)
	_ = s.Edit(func(s *Store) error {
		if acc != "" {
			s.Google.Account = acc
		}
		s.Google.LastTest = time.Now().Format("2006-01-02 15:04")
		s.Google.LastTestOK = err == nil
		return nil
	})
	return err
}
