package main

import (
	"testing"
	"time"
)

func testStore() *Store {
	return &Store{
		Google: GoogleCfg{ClientID: "id", ClientSecret: "sec", RefreshToken: "rt", FolderID: "f"},
		XD:     XDCfg{Decryption: "mlkem768x25519plus.native.600s.k", Encryption: "mlkem768x25519plus.native.0rtt.k", ApiPort: 1234, Concurrency: 32},
		Clients: []*Client{
			{ID: "a", Name: "on", Enabled: true},
			{ID: "b", Name: "off", Enabled: false},
			{ID: "c", Name: "full", Enabled: true, QuotaGB: 1, Up: 1 << 30},
			{ID: "d", Name: "old", Enabled: true, Expire: "2020-01-01"},
		},
	}
}

func TestServerConfigOnlyActiveClients(t *testing.T) {
	s := testStore()
	cfg := serverConfig(s, time.Now())
	in := cfg["inbounds"].([]any)[0].(map[string]any)
	cl := in["settings"].(map[string]any)["clients"].([]map[string]any)
	if len(cl) != 1 || cl[0]["id"] != "a" {
		t.Fatalf("clients = %v", cl)
	}
	xs := in["streamSettings"].(map[string]any)["xdriveSettings"].(map[string]any)
	if _, ok := xs["concurrency"]; ok {
		t.Fatal("concurrency belongs to the client side")
	}
}

func TestClientConfigHasMuxAndSecrets(t *testing.T) {
	s := testStore()
	cfg := clientConfig(s, s.Clients[0])
	out := cfg["outbounds"].([]any)[0].(map[string]any)
	if out["mux"].(map[string]any)["enabled"] != true {
		t.Fatal("mux must be on")
	}
	xs := out["streamSettings"].(map[string]any)["xdriveSettings"].(map[string]any)
	if sec := xs["secrets"].([]string); len(sec) != 3 || sec[2] != "rt" {
		t.Fatalf("secrets = %v", sec)
	}
	if out["settings"].(map[string]any)["address"] != driveHost {
		t.Fatal("client must dial a Google host, not a placeholder")
	}
	if xs["concurrency"] != 32 {
		t.Fatal("concurrency missing on the client")
	}
}

func TestExpireLastDayStillWorks(t *testing.T) {
	c := &Client{Enabled: true, Expire: "2027-01-31"}
	day, _ := time.ParseInLocation("2006-01-02 15:04", "2027-01-31 23:00", time.Local)
	if ok, _ := c.Active(day); !ok {
		t.Fatal("should work on its last day")
	}
	if ok, why := c.Active(day.Add(2 * time.Hour)); ok || why != "expired" {
		t.Fatal("should be expired the next day")
	}
}

func TestSubURL(t *testing.T) {
	p := PanelCfg{Listen: "0.0.0.0:2222", BasePath: "/abc/", PublicHost: "1.2.3.4"}
	if got := subURL(p, "tok"); got != "http://1.2.3.4:2222/s/tok" {
		t.Fatal(got)
	}
}

func TestAsciiDigits(t *testing.T) {
	if asciiDigits("۲۶.۱۲.۲۲") != "26.12.22" {
		t.Fatal("persian digits")
	}
}
