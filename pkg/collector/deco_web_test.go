package collector

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAESCBCRoundTrip(t *testing.T) {
	key := "1234567890123456"
	iv := "6543210987654321"
	plain := `{"operation":"read","params":{"device_mac":"default"}}`

	enc, err := aesEncryptBase64(key, iv, plain)
	if err != nil {
		t.Fatalf("aesEncryptBase64 failed: %v", err)
	}
	dec, err := aesDecryptBase64(key, iv, enc)
	if err != nil {
		t.Fatalf("aesDecryptBase64 failed: %v", err)
	}
	if string(dec) != plain {
		t.Fatalf("got %q, want %q", string(dec), plain)
	}
}

func TestMaybeBase64Decode(t *testing.T) {
	if got := maybeBase64Decode(base64.StdEncoding.EncodeToString([]byte("Living Room"))); got != "Living Room" {
		t.Fatalf("got %q, want Living Room", got)
	}
	if got := maybeBase64Decode("Bedroom"); got != "Bedroom" {
		t.Fatalf("got %q, want Bedroom", got)
	}
}

func TestDecoWebCollectorMockFlow(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}
	nHex := priv.PublicKey.N.Text(16)
	eHex := big.NewInt(int64(priv.PublicKey.E)).Text(16)

	var sessionKey, sessionIV string

	decryptRSAChunks := func(hexStr string) string {
		// 1024-bit RSA => 128-byte blocks => 256 hex chars per block
		// Our encoder trims leading zero pairs only rarely, handle 256-char chunks
		var out strings.Builder
		for len(hexStr) > 0 {
			chunkLen := 256
			if len(hexStr) < chunkLen {
				chunkLen = len(hexStr)
			}
			chunkHex := hexStr[:chunkLen]
			hexStr = hexStr[chunkLen:]
			bi := new(big.Int)
			bi.SetString(chunkHex, 16)
			ct := make([]byte, priv.Size())
			bi.FillBytes(ct)
			pt, err := rsa.DecryptPKCS1v15(rand.Reader, priv, ct)
			if err != nil {
				t.Fatalf("RSA decrypt failed: %v", err)
			}
			out.Write(pt)
		}
		return out.String()
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		form := r.URL.Query().Get("form")
		switch form {
		case "keys":
			json.NewEncoder(w).Encode(map[string]any{
				"error_code": 0,
				"result": map[string]any{
					"username": "",
					"password": []string{nHex, eHex},
				},
			})
		case "auth":
			json.NewEncoder(w).Encode(map[string]any{
				"error_code": 0,
				"result": map[string]any{
					"key": []string{nHex, eHex},
					"seq": 1000,
				},
			})
		case "login":
			bodyBytes, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("ReadAll failed: %v", err)
			}
			bodyStr := string(bodyBytes)
			if !strings.HasPrefix(bodyStr, "sign=") {
				t.Fatalf("expected sign= before data= in body, got %q", bodyStr)
			}
			vals, err := url.ParseQuery(bodyStr)
			if err != nil {
				t.Fatalf("ParseQuery failed: %v", err)
			}
			sig := decryptRSAChunks(vals.Get("sign"))
			// Parse k=...&i=...&h=...&s=...
			for _, part := range strings.Split(sig, "&") {
				kv := strings.SplitN(part, "=", 2)
				if len(kv) == 2 {
					if kv[0] == "k" {
						sessionKey = kv[1]
					} else if kv[0] == "i" {
						sessionIV = kv[1]
					}
				}
			}
			if sessionKey == "" || sessionIV == "" {
				t.Fatalf("missing AES key/iv in signature: %q", sig)
			}
			respPlain := `{"error_code":0,"result":{"stok":"test-token-123"}}`
			enc, _ := aesEncryptBase64(sessionKey, sessionIV, respPlain)
			json.NewEncoder(w).Encode(map[string]string{"data": enc})

		case "performance":
			respPlain := `{"error_code":0,"result":{"cpu_usage":0.23,"mem_usage":0.54}}`
			enc, _ := aesEncryptBase64(sessionKey, sessionIV, respPlain)
			json.NewEncoder(w).Encode(map[string]string{"data": enc})

		case "device_list":
			respPlain := fmt.Sprintf(`{"error_code":0,"result":{"device_list":[
				{"role":"master","device_model":"BE63","mac":"AA-BB-CC-DD-EE-01","device_ip":"192.168.68.1","software_ver":"1.2.0","nickname":"Office","inet_status":"online"},
				{"role":"slave","device_model":"BE63","mac":"AA-BB-CC-DD-EE-02","device_ip":"192.168.68.50","software_ver":"1.2.0","nickname":"custom","custom_nickname":"%s","inet_status":"online","connection_type":["band5","band6"],"signal_level":{"band5":"3","band6":"2"},"signal_strength":{"band5":-43},"rx_rate_list":{"band5":1921,"band6":2882},"tx_rate_list":{"band5":1921,"band6":2882}}
			]}}`, base64.StdEncoding.EncodeToString([]byte("Upstairs Hall")))
			enc, _ := aesEncryptBase64(sessionKey, sessionIV, respPlain)
			json.NewEncoder(w).Encode(map[string]string{"data": enc})

		case "client_list":
			respPlain := fmt.Sprintf(`{"error_code":0,"result":{"client_list":[
				{"name":"%s","mac":"11-22-33-44-55-01","ip":"192.168.68.86","client_type":"pc","connection_type":"wired","interface":"main","online":true,"down_speed":1200,"up_speed":300},
				{"name":"%s","mac":"11-22-33-44-55-02","ip":"192.168.68.88","client_type":"phone","connection_type":"band6","interface":"mlo","online":true,"down_speed":500,"up_speed":100}
			]}}`,
				base64.StdEncoding.EncodeToString([]byte("joshuatree")),
				base64.StdEncoding.EncodeToString([]byte("MacBook")),
			)
			enc, _ := aesEncryptBase64(sessionKey, sessionIV, respPlain)
			json.NewEncoder(w).Encode(map[string]string{"data": enc})

		case "wan_ipv4":
			respPlain := `{"error_code":0,"result":{"wan":{"ip_info":{"ip":"198.51.100.10","gateway":"192.168.1.254"}}}}`
			enc, _ := aesEncryptBase64(sessionKey, sessionIV, respPlain)
			json.NewEncoder(w).Encode(map[string]string{"data": enc})

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pwFile := filepath.Join(t.TempDir(), "deco.pass")
	if err := os.WriteFile(pwFile, []byte("supersecret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	c := NewDecoWebCollector(srv.URL, pwFile)
	c.scrapeOnce(context.Background())

	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.scrapeSuccess != 1 {
		t.Fatalf("expected scrapeSuccess=1, got %v", c.scrapeSuccess)
	}
	if c.cpuPercent != 23 || c.memPercent != 54 {
		t.Fatalf("unexpected cpu/mem: cpu=%v mem=%v", c.cpuPercent, c.memPercent)
	}
	if len(c.nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(c.nodes))
	}
	if c.nodes[1].Name != "Upstairs Hall" || c.nodes[1].Signal5G == nil || *c.nodes[1].Signal5G != 3 {
		t.Fatalf("unexpected slave node: %+v", c.nodes[1])
	}
	if c.nodes[1].SignalDBm["5GHz"] != -43 || c.nodes[1].BackhaulRxMbps["6GHz"] != 2882 {
		t.Fatalf("unexpected backhaul stats: dbm=%v rx=%v", c.nodes[1].SignalDBm, c.nodes[1].BackhaulRxMbps)
	}
	if len(c.clients) != 2 {
		t.Fatalf("expected 2 clients, got %d", len(c.clients))
	}
	if c.clients[0].Name != "joshuatree" || c.clients[0].ConnectionType != "Wired" {
		t.Fatalf("unexpected client 0: %+v", c.clients[0])
	}
	if c.clients[1].Name != "MacBook" || c.clients[1].ConnectionType != "MLO" {
		t.Fatalf("unexpected client 1: %+v", c.clients[1])
	}
}

func TestSyslogHealthAndClientTransitions(t *testing.T) {
	c := NewDecoWebCollector("http://127.0.0.1", "/nonexistent")

	sampleLines := []string{
		"Thu Nov 26 21:45:15 2026 daemon.err client_mgmt: client(AA-BB-CC-DD-EE-11) disconnected",
		"Thu Nov 26 21:45:19 2026 daemon.err client_mgmt: wireless client associate or disassociate.",
		"Thu Nov 26 21:45:43 2026 daemon.err udhcpd[29551]: Sending ACK to 192.168.68.75",
		"Thu Nov 26 21:47:20 2026 daemon.err client_mgmt: client(AA-BB-CC-DD-EE-22) not found in arp table disconnect_counter=0",
		"Thu Nov 26 21:47:21 2026 daemon.err wandetect3: fopen /tmp/access_mode failed.", // noise, ignored
		"Thu Nov 26 21:47:22 2026 kern.warn kernel: DFS radar detected on channel 52",
	}
	// Process twice to ensure deduplication works
	c.processSyslogLines(sampleLines)
	c.processSyslogLines(sampleLines)

	if c.syslogClientDisconn != 1 || c.syslogClientAssoc != 1 || c.syslogDHCPAcks != 1 || c.syslogARPMisses != 1 || c.syslogWANEssErrors != 1 {
		t.Fatalf("unexpected syslog counts: disconn=%v assoc=%v dhcp=%v arp=%v wan=%v",
			c.syslogClientDisconn, c.syslogClientAssoc, c.syslogDHCPAcks, c.syslogARPMisses, c.syslogWANEssErrors)
	}

	// Test client transitions: initial baseline -> disconnect + band change -> reconnect
	c.updateClientTransitionsLocked([]DecoClient{
		{Name: "MacBook", MAC: "AA:11", Online: true, ConnectionType: "6GHz"},
		{Name: "iPhone", MAC: "BB:22", Online: true, ConnectionType: "5GHz"},
	})
	c.updateClientTransitionsLocked([]DecoClient{
		{Name: "MacBook", MAC: "AA:11", Online: false, ConnectionType: "6GHz"},
		{Name: "iPhone", MAC: "BB:22", Online: true, ConnectionType: "2.4GHz"},
	})
	c.updateClientTransitionsLocked([]DecoClient{
		{Name: "MacBook", MAC: "AA:11", Online: true, ConnectionType: "5GHz"},
		{Name: "iPhone", MAC: "BB:22", Online: true, ConnectionType: "2.4GHz"},
	})
	if c.clientDisconnects != 1 || c.clientReconnects != 1 || c.clientBandChanges != 1 {
		t.Fatalf("unexpected transitions: disconn=%v reconn=%v band=%v",
			c.clientDisconnects, c.clientReconnects, c.clientBandChanges)
	}
	if c.clientFlaps["AA:11|disconnect"].Count != 1 || c.clientFlaps["AA:11|reconnect"].Count != 1 || c.clientFlaps["BB:22|band_change"].Count != 1 {
		t.Fatalf("unexpected per-client flap counts: %+v", c.clientFlaps)
	}
}

func TestHostSpeedtestCollector(t *testing.T) {
	failNext := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failNext {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(hostSpeedtestResponse{
			DownloadMbps:   500.65,
			UploadMbps:     53.14,
			LatencySeconds: 0.0266,
			PingJitterMs:   6.7,
			DLLatencyMs:    74.3,
			ULLatencyMs:    119.8,
			ServerName:     "Unwired",
			ServerLocation: "San Francisco, CA",
		})
	}))
	defer srv.Close()

	st := NewSpeedtestCollector(srv.URL, 0)
	st.runSpeedtest(context.Background())

	if st.runSuccess != 1 || st.dlSpeed != 500.65 || st.ulSpeed != 53.14 || st.ulLatencyMs != 119.8 {
		t.Fatalf("unexpected speedtest result: %+v", st)
	}

	// Ensure a failed run marks runSuccess=0 without zeroing out the previous good measurements
	failNext = true
	st.runSpeedtest(context.Background())
	if st.runSuccess != 0 || st.dlSpeed != 500.65 || st.ulSpeed != 53.14 {
		t.Fatalf("expected failure to preserve last good speeds, got: %+v", st)
	}
}


