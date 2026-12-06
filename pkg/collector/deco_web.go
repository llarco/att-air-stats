package collector

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// DecoWebCollector scrapes the TP-Link Deco local encrypted LuCI Web API
// for CPU/memory usage, mesh node inventory & status, and connected clients.
type DecoWebCollector struct {
	mu           sync.RWMutex
	baseURL      string
	passwordPath string
	client       *http.Client

	// Session state (protected by sessionMu)
	sessionMu sync.Mutex
	stok      string
	aesKey    string
	aesIV     string
	rsaPub    *rsa.PublicKey
	seq       int
	hash      string

	// Cached telemetry snapshot
	scrapeSuccess float64
	cpuPercent    float64
	memPercent    float64
	nodes         []DecoMeshNode
	clients       []DecoClient
	wanIPv4       string
	wanGateway    string

	// Client transition & Deco syslog stability counters
	prevClients          map[string]DecoClient
	lastClientSampleAt   time.Time
	clientBytes          map[string]*clientByteState
	clientDisconnects    float64
	clientReconnects     float64
	clientBandChanges    float64
	clientFlaps          map[string]*clientFlapState
	scrapeCount          int
	seenSyslog           map[string]struct{}
	seenSyslogOrder      []string
	syslogClientAssoc    float64
	syslogClientDisconn  float64
	syslogDHCPAcks       float64
	syslogARPMisses      float64
	syslogWANEssErrors   float64
	syslogScrapeSuccess  float64
}

type clientFlapState struct {
	Name   string
	MAC    string
	Reason string
	Count  float64
}

type clientByteState struct {
	Name    string
	MAC     string
	RxBytes float64
	TxBytes float64
}

type DecoMeshNode struct {
	Name            string
	Role            string
	Model           string
	MAC             string
	IP              string
	Firmware        string
	Online          bool
	ConnectionType  string
	Signal2G        *float64
	Signal5G        *float64
	Signal6G        *float64
	SignalDBm       map[string]float64
	BackhaulRxMbps  map[string]float64
	BackhaulTxMbps  map[string]float64
	ClientsOnline   int
	TrafficDownMbps float64
	TrafficUpMbps   float64
	BackhaulUtilPct float64
}

type DecoClient struct {
	Name           string
	MAC            string
	IP             string
	ClientType     string
	ConnectionType string
	Interface      string
	Online         bool
	DownKbps       float64
	UpKbps         float64
}

func NewDecoWebCollector(baseURL, passwordPath string) *DecoWebCollector {
	jar, _ := cookiejar.New(nil)
	return &DecoWebCollector{
		baseURL:      strings.TrimSuffix(baseURL, "/"),
		passwordPath: passwordPath,
		client: &http.Client{
			Jar:     jar,
			Timeout: 6 * time.Second,
		},
		prevClients: make(map[string]DecoClient),
		clientBytes: make(map[string]*clientByteState),
		clientFlaps: make(map[string]*clientFlapState),
		seenSyslog:  make(map[string]struct{}),
	}
}

func (c *DecoWebCollector) RunLoop(ctx context.Context, interval time.Duration) {
	log.Printf("Starting Deco Web API loop (url=%s, interval=%v)...", c.baseURL, interval)
	c.scrapeOnce(ctx)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.scrapeOnce(ctx)
		}
	}
}

func (c *DecoWebCollector) readPassword() (string, error) {
	data, err := os.ReadFile(c.passwordPath)
	if err != nil {
		return "", err
	}
	pw := strings.TrimSpace(string(data))
	if pw == "" {
		return "", errors.New("deco password file is empty")
	}
	return pw, nil
}

// --- Crypto helpers matching TP-Link Deco tpEncrypt.js & encrypt.js ---

func parseRSAPublicKeyHex(nHex, eHex string) (*rsa.PublicKey, error) {
	n := new(big.Int)
	if _, ok := n.SetString(strings.TrimSpace(nHex), 16); !ok {
		return nil, fmt.Errorf("invalid RSA modulus hex")
	}
	e64, err := strconv.ParseInt(strings.TrimSpace(eHex), 16, 64)
	if err != nil || e64 <= 0 {
		return nil, fmt.Errorf("invalid RSA exponent hex %q: %w", eHex, err)
	}
	return &rsa.PublicKey{N: n, E: int(e64)}, nil
}

// rsaEncryptChunkedHex matches tpEncrypt.js: chunks plaintext into 53-byte segments,
// encrypts each with RSA PKCS#1 v1.5, and formats as even-length lowercase hex.
func rsaEncryptChunkedHex(pub *rsa.PublicKey, plaintext string) (string, error) {
	var out strings.Builder
	data := []byte(plaintext)
	const chunkSize = 53
	for start := 0; start < len(data); start += chunkSize {
		end := start + chunkSize
		if end > len(data) {
			end = len(data)
		}
		ct, err := rsa.EncryptPKCS1v15(rand.Reader, pub, data[start:end])
		if err != nil {
			return "", err
		}
		out.WriteString(hex.EncodeToString(ct))
	}
	return out.String(), nil
}

func randomDigits(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = '0' + (buf[i] % 10)
	}
	return string(buf), nil
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("invalid padded data length")
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > blockSize || pad > len(data) {
		return nil, errors.New("invalid pkcs7 padding")
	}
	for i := len(data) - pad; i < len(data); i++ {
		if int(data[i]) != pad {
			return nil, errors.New("corrupted pkcs7 padding")
		}
	}
	return data[:len(data)-pad], nil
}

func aesEncryptBase64(key, iv, plaintext string) (string, error) {
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return "", err
	}
	padded := pkcs7Pad([]byte(plaintext), aes.BlockSize)
	ct := make([]byte, len(padded))
	mode := cipher.NewCBCEncrypter(block, []byte(iv))
	mode.CryptBlocks(ct, padded)
	return base64.StdEncoding.EncodeToString(ct), nil
}

func aesDecryptBase64(key, iv, b64 string) ([]byte, error) {
	ct, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return nil, err
	}
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("invalid AES ciphertext length %d", len(ct))
	}
	pt := make([]byte, len(ct))
	mode := cipher.NewCBCDecrypter(block, []byte(iv))
	mode.CryptBlocks(pt, ct)
	return pkcs7Unpad(pt, aes.BlockSize)
}

func (c *DecoWebCollector) postPlainJSON(ctx context.Context, path string, payload any) ([]byte, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Host = "192.168.68.1"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, path, string(respBytes))
	}
	return respBytes, nil
}

func (c *DecoWebCollector) postEncrypted(ctx context.Context, path string, payload any, isLogin bool) ([]byte, error) {
	plainBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	encData, err := aesEncryptBase64(c.aesKey, c.aesIV, string(plainBytes))
	if err != nil {
		return nil, err
	}

	seqSum := c.seq + len(encData)
	var sigPlain string
	if isLogin {
		sigPlain = fmt.Sprintf("k=%s&i=%s&h=%s&s=%d", c.aesKey, c.aesIV, c.hash, seqSum)
	} else {
		sigPlain = fmt.Sprintf("h=%s&s=%d", c.hash, seqSum)
	}
	sign, err := rsaEncryptChunkedHex(c.rsaPub, sigPlain)
	if err != nil {
		return nil, err
	}

	// TP-Link uhttpd requires "sign" BEFORE "data" in the body and Content-Type: application/json
	body := "sign=" + url.QueryEscape(sign) + "&data=" + url.QueryEscape(encData)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Host = "192.168.68.1"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, path, string(respBytes))
	}

	var wrapper struct {
		Data      string `json:"data"`
		ErrorCode any    `json:"error_code"`
	}
	if err := json.Unmarshal(respBytes, &wrapper); err != nil {
		return nil, fmt.Errorf("failed to parse encrypted envelope from %s: %w", path, err)
	}
	if wrapper.Data == "" {
		return nil, fmt.Errorf("empty encrypted payload from %s (error_code=%v)", path, wrapper.ErrorCode)
	}

	decBytes, err := aesDecryptBase64(c.aesKey, c.aesIV, wrapper.Data)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt payload from %s: %w", path, err)
	}
	return decBytes, nil
}

func (c *DecoWebCollector) login(ctx context.Context) error {
	password, err := c.readPassword()
	if err != nil {
		return err
	}

	// Reset cookie jar on fresh login
	jar, _ := cookiejar.New(nil)
	c.client.Jar = jar
	c.stok = ""

	// 1. Fetch password RSA key
	keysRaw, err := c.postPlainJSON(ctx, "/cgi-bin/luci/;stok=/login?form=keys", map[string]string{"operation": "read"})
	if err != nil {
		return fmt.Errorf("login keys failed: %w", err)
	}
	var keysResp struct {
		Result struct {
			Password []string `json:"password"`
		} `json:"result"`
		ErrorCode int `json:"error_code"`
	}
	if err := json.Unmarshal(keysRaw, &keysResp); err != nil || len(keysResp.Result.Password) < 2 {
		return fmt.Errorf("unexpected login keys response: %s", string(keysRaw))
	}
	pwPub, err := parseRSAPublicKeyHex(keysResp.Result.Password[0], keysResp.Result.Password[1])
	if err != nil {
		return err
	}
	encPassword, err := rsaEncryptChunkedHex(pwPub, password)
	if err != nil {
		return fmt.Errorf("password RSA encrypt failed: %w", err)
	}

	// 2. Fetch auth RSA key & seq
	authRaw, err := c.postPlainJSON(ctx, "/cgi-bin/luci/;stok=/login?form=auth", map[string]string{"operation": "read"})
	if err != nil {
		return fmt.Errorf("login auth failed: %w", err)
	}
	var authResp struct {
		Result struct {
			Key []string `json:"key"`
			Seq int      `json:"seq"`
		} `json:"result"`
		ErrorCode int `json:"error_code"`
	}
	if err := json.Unmarshal(authRaw, &authResp); err != nil || len(authResp.Result.Key) < 2 {
		return fmt.Errorf("unexpected login auth response: %s", string(authRaw))
	}
	authPub, err := parseRSAPublicKeyHex(authResp.Result.Key[0], authResp.Result.Key[1])
	if err != nil {
		return err
	}

	// 3. Prepare AES session keys & MD5("admin" + password)
	aesKey, err := randomDigits(16)
	if err != nil {
		return err
	}
	aesIV, err := randomDigits(16)
	if err != nil {
		return err
	}
	sum := md5.Sum([]byte("admin" + password))

	c.aesKey = aesKey
	c.aesIV = aesIV
	c.rsaPub = authPub
	c.seq = authResp.Result.Seq
	c.hash = hex.EncodeToString(sum[:])

	// 4. Encrypted login request
	loginPayload := map[string]any{
		"operation": "login",
		"params": map[string]string{
			"password": encPassword,
		},
	}
	loginDec, err := c.postEncrypted(ctx, "/cgi-bin/luci/;stok=/login?form=login", loginPayload, true)
	if err != nil {
		return fmt.Errorf("encrypted login failed: %w", err)
	}

	var loginResp struct {
		Result struct {
			Stok string `json:"stok"`
		} `json:"result"`
		ErrorCode any `json:"error_code"`
	}
	if err := json.Unmarshal(loginDec, &loginResp); err != nil {
		return fmt.Errorf("failed to parse decrypted login response: %w", err)
	}
	if loginResp.Result.Stok == "" {
		return fmt.Errorf("deco login rejected (error_code=%v, body=%s)", loginResp.ErrorCode, string(loginDec))
	}

	c.stok = loginResp.Result.Stok
	log.Println("Authenticated with Deco Web API successfully.")
	return nil
}

// callAPI calls a Deco /admin/... endpoint, automatically logging in or re-authenticating once on session expiry.
func (c *DecoWebCollector) callAPI(ctx context.Context, adminPath string, payload any) (json.RawMessage, error) {
	c.sessionMu.Lock()
	defer c.sessionMu.Unlock()

	for attempt := 0; attempt < 2; attempt++ {
		if c.stok == "" {
			if err := c.login(ctx); err != nil {
				return nil, err
			}
		}

		fullPath := "/cgi-bin/luci/;stok=" + c.stok + adminPath
		decBytes, err := c.postEncrypted(ctx, fullPath, payload, false)
		if err == nil {
			var envelope struct {
				Result    json.RawMessage `json:"result"`
				ErrorCode any             `json:"error_code"`
			}
			if jErr := json.Unmarshal(decBytes, &envelope); jErr == nil && isZeroErrorCode(envelope.ErrorCode) {
				return envelope.Result, nil
			}
			// Session timeout / user conflict: force re-login on next attempt
			c.stok = ""
			if attempt == 1 {
				return nil, fmt.Errorf("deco API %s returned error: %s", adminPath, string(decBytes))
			}
			continue
		}

		c.stok = ""
		if attempt == 1 {
			return nil, err
		}
	}
	return nil, errors.New("unreachable")
}

func isZeroErrorCode(v any) bool {
	if v == nil {
		return true
	}
	switch t := v.(type) {
	case float64:
		return t == 0
	case int:
		return t == 0
	case string:
		return t == "0" || t == ""
	default:
		return false
	}
}

func maybeBase64Decode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// Only decode if length is multiple of 4 and looks like standard base64
	if len(s)%4 == 0 {
		if decoded, err := base64.StdEncoding.DecodeString(s); err == nil && utf8.Valid(decoded) && isPrintableString(string(decoded)) {
			// Ensure roundtrip matches so plain ASCII words like "Main" or "Home" aren't mangled
			if base64.StdEncoding.EncodeToString(decoded) == s {
				return strings.TrimSpace(string(decoded))
			}
		}
	}
	return s
}

func isPrintableString(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 && r != '\t' {
			return false
		}
	}
	return true
}

func parseFlexibleFloat(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return f, true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

func normalizeConnectionLabel(connType, iface string) string {
	if strings.EqualFold(iface, "mlo") {
		return "MLO"
	}
	switch strings.ToLower(strings.TrimSpace(connType)) {
	case "band2_4":
		return "2.4GHz"
	case "band5", "band5_1", "band5_2":
		return "5GHz"
	case "band6", "band6_1", "band6_2":
		return "6GHz"
	case "wired", "eth", "ethernet":
		return "Wired"
	case "mlo":
		return "MLO"
	case "":
		if iface != "" {
			return iface
		}
		return "Other"
	default:
		return connType
	}
}

func (c *DecoWebCollector) scrapeOnce(ctx context.Context) {
	if _, err := c.readPassword(); err != nil {
		c.mu.Lock()
		c.scrapeSuccess = 0
		c.mu.Unlock()
		return
	}

	var (
		cpuPct  float64
		memPct  float64
		nodes   []DecoMeshNode
		clients []DecoClient
		wanIP   string
		wanGW   string
		anyOK   bool
	)

	// 1. CPU & Memory performance
	if res, err := c.callAPI(ctx, "/admin/network?form=performance", map[string]string{"operation": "read"}); err == nil {
		var perf struct {
			CPUUsage json.RawMessage `json:"cpu_usage"`
			MemUsage json.RawMessage `json:"mem_usage"`
		}
		if json.Unmarshal(res, &perf) == nil {
			if v, ok := parseFlexibleFloat(perf.CPUUsage); ok {
				if v <= 1.0 {
					v *= 100.0
				}
				cpuPct = v
			}
			if v, ok := parseFlexibleFloat(perf.MemUsage); ok {
				if v <= 1.0 {
					v *= 100.0
				}
				memPct = v
			}
			anyOK = true
		}
	} else {
		log.Printf("Deco Web API performance scrape failed: %v", err)
	}

	// 2. Mesh nodes list
	if res, err := c.callAPI(ctx, "/admin/device?form=device_list", map[string]string{"operation": "read"}); err == nil {
		var devResp struct {
			DeviceList []struct {
				Role           string          `json:"role"`
				DeviceModel    string          `json:"device_model"`
				MAC            string          `json:"mac"`
				DeviceIP       string          `json:"device_ip"`
				SoftwareVer    string          `json:"software_ver"`
				Nickname       string          `json:"nickname"`
				CustomNickname string          `json:"custom_nickname"`
				InetStatus     string          `json:"inet_status"`
				GroupStatus    string          `json:"group_status"`
				Online         *bool           `json:"online"`
				ConnectionType json.RawMessage `json:"connection_type"`
				SignalLevel struct {
					Band24 json.RawMessage `json:"band2_4"`
					Band5  json.RawMessage `json:"band5"`
					Band6  json.RawMessage `json:"band6"`
				} `json:"signal_level"`
				SignalStrength map[string]json.RawMessage `json:"signal_strength"`
				RxRateList     map[string]json.RawMessage `json:"rx_rate_list"`
				TxRateList     map[string]json.RawMessage `json:"tx_rate_list"`
			} `json:"device_list"`
		}
		if json.Unmarshal(res, &devResp) == nil {
			for _, d := range devResp.DeviceList {
				name := d.Nickname
				if strings.EqualFold(name, "custom") && d.CustomNickname != "" {
					name = maybeBase64Decode(d.CustomNickname)
				} else if name == "" && d.CustomNickname != "" {
					name = maybeBase64Decode(d.CustomNickname)
				}
				if name == "" {
					name = d.DeviceModel + "-" + d.MAC
				}

				online := false
				if d.Online != nil {
					online = *d.Online
				} else if strings.EqualFold(d.InetStatus, "online") || strings.EqualFold(d.GroupStatus, "connected") {
					online = true
				}

				connStr := ""
				if len(d.ConnectionType) > 0 && string(d.ConnectionType) != "null" {
					var arr []string
					var single string
					if json.Unmarshal(d.ConnectionType, &arr) == nil {
						connStr = strings.Join(arr, ",")
					} else if json.Unmarshal(d.ConnectionType, &single) == nil {
						connStr = single
					}
				}
				if connStr == "" && strings.EqualFold(d.Role, "master") {
					connStr = "primary"
				}

				node := DecoMeshNode{
					Name:           name,
					Role:           d.Role,
					Model:          d.DeviceModel,
					MAC:            d.MAC,
					IP:             d.DeviceIP,
					Firmware:       d.SoftwareVer,
					Online:         online,
					ConnectionType: connStr,
					SignalDBm:      make(map[string]float64),
					BackhaulRxMbps: make(map[string]float64),
					BackhaulTxMbps: make(map[string]float64),
				}
				if v, ok := parseFlexibleFloat(d.SignalLevel.Band24); ok && v > 0 {
					node.Signal2G = &v
				}
				if v, ok := parseFlexibleFloat(d.SignalLevel.Band5); ok && v > 0 {
					node.Signal5G = &v
				}
				if v, ok := parseFlexibleFloat(d.SignalLevel.Band6); ok && v > 0 {
					node.Signal6G = &v
				}
				for band, raw := range d.SignalStrength {
					if v, ok := parseFlexibleFloat(raw); ok && v != 0 {
						node.SignalDBm[normalizeConnectionLabel(band, "")] = v
					}
				}
				for band, raw := range d.RxRateList {
					if v, ok := parseFlexibleFloat(raw); ok && v > 0 {
						node.BackhaulRxMbps[normalizeConnectionLabel(band, "")] = v
					}
				}
				for band, raw := range d.TxRateList {
					if v, ok := parseFlexibleFloat(raw); ok && v > 0 {
						node.BackhaulTxMbps[normalizeConnectionLabel(band, "")] = v
					}
				}
				nodes = append(nodes, node)
			}
			anyOK = true
		}
	} else {
		log.Printf("Deco Web API device_list scrape failed: %v", err)
	}

	// 2b. Per-node connected clients & live traffic (used to measure satellite backhaul utilization)
	for i := range nodes {
		if nodes[i].MAC == "" {
			continue
		}
		nodePayload := map[string]any{
			"operation": "read",
			"params":    map[string]string{"device_mac": nodes[i].MAC},
		}
		res, err := c.callAPI(ctx, "/admin/client?form=client_list", nodePayload)
		if err != nil {
			continue
		}
		var nodeClResp struct {
			ClientList []struct {
				Online    any             `json:"online"`
				DownSpeed json.RawMessage `json:"down_speed"`
				UpSpeed   json.RawMessage `json:"up_speed"`
			} `json:"client_list"`
		}
		if json.Unmarshal(res, &nodeClResp) != nil {
			continue
		}
		var onlineCount int
		var downKBps, upKBps float64
		for _, cl := range nodeClResp.ClientList {
			online := false
			switch v := cl.Online.(type) {
			case bool:
				online = v
			case float64:
				online = v != 0
			case string:
				online = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "online")
			}
			if !online {
				continue
			}
			onlineCount++
			if d, ok := parseFlexibleFloat(cl.DownSpeed); ok && d > 0 {
				downKBps += d
			}
			if u, ok := parseFlexibleFloat(cl.UpSpeed); ok && u > 0 {
				upKBps += u
			}
		}
		nodes[i].ClientsOnline = onlineCount
		// Deco reports client speeds in Kbps (1000 bits/s); convert to Mbps.
		nodes[i].TrafficDownMbps = downKBps / 1000.0
		nodes[i].TrafficUpMbps = upKBps / 1000.0

		if !strings.EqualFold(nodes[i].Role, "master") {
			var capMbps float64
			bands := make(map[string]struct{})
			for b := range nodes[i].BackhaulRxMbps {
				bands[b] = struct{}{}
			}
			for b := range nodes[i].BackhaulTxMbps {
				bands[b] = struct{}{}
			}
			for b := range bands {
				rx := nodes[i].BackhaulRxMbps[b]
				tx := nodes[i].BackhaulTxMbps[b]
				if rx > 0 && tx > 0 {
					capMbps += (rx + tx) / 2.0
				} else if rx > 0 {
					capMbps += rx
				} else {
					capMbps += tx
				}
			}
			if capMbps > 0 {
				nodes[i].BackhaulUtilPct = ((nodes[i].TrafficDownMbps + nodes[i].TrafficUpMbps) / capMbps) * 100.0
			}
		}
	}

	// 3. Connected clients list
	clientPayload := map[string]any{
		"operation": "read",
		"params":    map[string]string{"device_mac": "default"},
	}
	if res, err := c.callAPI(ctx, "/admin/client?form=client_list", clientPayload); err == nil {
		var clResp struct {
			ClientList []struct {
				Name           string          `json:"name"`
				MAC            string          `json:"mac"`
				IP             string          `json:"ip"`
				ClientType     string          `json:"client_type"`
				ConnectionType string          `json:"connection_type"`
				Interface      string          `json:"interface"`
				Online         any             `json:"online"`
				DownSpeed      json.RawMessage `json:"down_speed"`
				UpSpeed        json.RawMessage `json:"up_speed"`
			} `json:"client_list"`
		}
		if json.Unmarshal(res, &clResp) == nil {
			for _, cl := range clResp.ClientList {
				online := false
				switch v := cl.Online.(type) {
				case bool:
					online = v
				case float64:
					online = v != 0
				case string:
					online = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "online")
				}
				down, _ := parseFlexibleFloat(cl.DownSpeed)
				up, _ := parseFlexibleFloat(cl.UpSpeed)

				name := maybeBase64Decode(cl.Name)
				if name == "" {
					name = cl.MAC
				}

				clients = append(clients, DecoClient{
					Name:           name,
					MAC:            cl.MAC,
					IP:             cl.IP,
					ClientType:     cl.ClientType,
					ConnectionType: normalizeConnectionLabel(cl.ConnectionType, cl.Interface),
					Interface:      cl.Interface,
					Online:         online,
					DownKbps:       down,
					UpKbps:         up,
				})
			}
			anyOK = true
		}
	} else {
		log.Printf("Deco Web API client_list scrape failed: %v", err)
	}

	// 4. WAN IPv4 info (best effort)
	if res, err := c.callAPI(ctx, "/admin/network?form=wan_ipv4", map[string]string{"operation": "read"}); err == nil {
		var wanResp struct {
			WAN struct {
				IPInfo struct {
					IP      string `json:"ip"`
					Gateway string `json:"gateway"`
				} `json:"ip_info"`
			} `json:"wan"`
		}
		if json.Unmarshal(res, &wanResp) == nil {
			wanIP = wanResp.WAN.IPInfo.IP
			wanGW = wanResp.WAN.IPInfo.Gateway
		}
	}

	// 5. Periodic Deco syslog health check (every 4th scrape = ~2 minutes, reads only the latest 2 pages)
	c.scrapeCount++
	if anyOK && (c.scrapeCount == 1 || c.scrapeCount%4 == 0) {
		c.scrapeSyslogHealth(ctx)
	}

	c.mu.Lock()
	if anyOK {
		c.scrapeSuccess = 1.0
		c.cpuPercent = cpuPct
		c.memPercent = memPct
		c.nodes = nodes
		c.updateClientTransitionsLocked(clients)
		c.updateClientBytesLocked(clients, time.Now())
		c.clients = clients
		c.wanIPv4 = wanIP
		c.wanGateway = wanGW
	} else {
		c.scrapeSuccess = 0.0
	}
	c.mu.Unlock()

	if anyOK {
		onlineClients := 0
		for _, cl := range clients {
			if cl.Online {
				onlineClients++
			}
		}
		log.Printf("Deco Web API updated: CPU=%.0f%%, Mem=%.0f%%, Nodes=%d, OnlineClients=%d/%d",
			cpuPct, memPct, len(nodes), onlineClients, len(clients))
	}
}

func (c *DecoWebCollector) updateClientTransitionsLocked(current []DecoClient) {
	if len(c.prevClients) == 0 {
		for _, cl := range current {
			c.prevClients[cl.MAC] = cl
		}
		return
	}

	seen := make(map[string]bool, len(current))
	for _, cl := range current {
		seen[cl.MAC] = true
		prev, existed := c.prevClients[cl.MAC]
		if existed {
			if prev.Online && !cl.Online {
				c.clientDisconnects++
				c.incClientFlapLocked(cl, "disconnect")
			} else if !prev.Online && cl.Online {
				c.clientReconnects++
				c.incClientFlapLocked(cl, "reconnect")
			} else if prev.Online && cl.Online && prev.ConnectionType != cl.ConnectionType {
				c.clientBandChanges++
				c.incClientFlapLocked(cl, "band_change")
			}
		}
		c.prevClients[cl.MAC] = cl
	}

	// Clients that vanished completely from client_list while previously online
	for mac, prev := range c.prevClients {
		if !seen[mac] && prev.Online {
			c.clientDisconnects++
			c.incClientFlapLocked(prev, "disconnect")
			prev.Online = false
			c.prevClients[mac] = prev
		}
	}
}

func (c *DecoWebCollector) incClientFlapLocked(cl DecoClient, reason string) {
	key := cl.MAC + "|" + reason
	st, ok := c.clientFlaps[key]
	if !ok {
		st = &clientFlapState{Name: cl.Name, MAC: cl.MAC, Reason: reason}
		c.clientFlaps[key] = st
	}
	if cl.Name != "" {
		st.Name = cl.Name
	}
	st.Count++
}

func (c *DecoWebCollector) updateClientBytesLocked(current []DecoClient, now time.Time) {
	if c.lastClientSampleAt.IsZero() {
		c.lastClientSampleAt = now
		for _, cl := range current {
			if cl.MAC == "" {
				continue
			}
			if _, ok := c.clientBytes[cl.MAC]; !ok {
				c.clientBytes[cl.MAC] = &clientByteState{Name: cl.Name, MAC: cl.MAC}
			}
		}
		return
	}

	dt := now.Sub(c.lastClientSampleAt).Seconds()
	c.lastClientSampleAt = now
	if dt <= 0 {
		return
	}
	if dt > 120 {
		dt = 120
	}

	// Deco client speeds are in Kbps (1 Kbps = 125 bytes/s).
	for _, cl := range current {
		if cl.MAC == "" {
			continue
		}
		st, ok := c.clientBytes[cl.MAC]
		if !ok {
			st = &clientByteState{Name: cl.Name, MAC: cl.MAC}
			c.clientBytes[cl.MAC] = st
		}
		if cl.Name != "" {
			st.Name = cl.Name
		}
		if cl.Online {
			if cl.DownKbps > 0 {
				st.RxBytes += cl.DownKbps * 125.0 * dt
			}
			if cl.UpKbps > 0 {
				st.TxBytes += cl.UpKbps * 125.0 * dt
			}
		}
	}
}

func (c *DecoWebCollector) processSyslogLines(lines []string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, exists := c.seenSyslog[line]; exists {
			continue
		}
		c.seenSyslog[line] = struct{}{}
		c.seenSyslogOrder = append(c.seenSyslogOrder, line)
		if len(c.seenSyslogOrder) > 2000 {
			oldest := c.seenSyslogOrder[0]
			c.seenSyslogOrder = c.seenSyslogOrder[1:]
			delete(c.seenSyslog, oldest)
		}

		lower := strings.ToLower(line)
		switch {
		case strings.Contains(lower, "wireless client associate or disassociate"):
			c.syslogClientAssoc++
		case strings.Contains(lower, "client(") && strings.Contains(lower, "disconnected"):
			c.syslogClientDisconn++
		case strings.Contains(lower, "udhcpd") && strings.Contains(lower, "sending ack"):
			c.syslogDHCPAcks++
		case strings.Contains(lower, "not found in arp table"):
			c.syslogARPMisses++
		case (strings.Contains(lower, "wan") || strings.Contains(lower, "radar") || strings.Contains(lower, "dfs") || strings.Contains(lower, "link down")) &&
			!strings.Contains(lower, "fopen /tmp/access_mode"):
			c.syslogWANEssErrors++
		}
	}
}

func (c *DecoWebCollector) scrapeSyslogHealth(ctx context.Context) {
	if _, err := c.callAPI(ctx, "/admin/log_export?form=feedback_log", map[string]any{
		"operation": "build",
		"params":    map[string]int{"level": 4},
	}); err != nil {
		c.mu.Lock()
		c.syslogScrapeSuccess = 0
		c.mu.Unlock()
		return
	}

	select {
	case <-ctx.Done():
		return
	case <-time.After(1500 * time.Millisecond):
	}

	readPage := func(idx int) (int, []string, error) {
		res, err := c.callAPI(ctx, "/admin/log_export?form=feedback_log", map[string]any{
			"operation": "read",
			"params":    map[string]int{"index": idx, "limit": 100},
		})
		if err != nil {
			return 0, nil, err
		}
		var page struct {
			TotalNum int               `json:"totalNum"`
			LogList  []json.RawMessage `json:"logList"`
		}
		if err := json.Unmarshal(res, &page); err != nil {
			return 0, nil, err
		}
		out := make([]string, 0, len(page.LogList))
		for _, item := range page.LogList {
			var s string
			if json.Unmarshal(item, &s) == nil {
				out = append(out, s)
				continue
			}
			var obj struct {
				Content string `json:"content"`
			}
			if json.Unmarshal(item, &obj) == nil && obj.Content != "" {
				out = append(out, obj.Content)
			}
		}
		return page.TotalNum, out, nil
	}

	totalPages, firstLines, err := readPage(0)
	if err != nil {
		c.mu.Lock()
		c.syslogScrapeSuccess = 0
		c.mu.Unlock()
		return
	}

	var recentLines []string
	if totalPages <= 1 {
		recentLines = firstLines
	} else {
		start := totalPages - 2
		if start < 0 {
			start = 0
		}
		for idx := start; idx < totalPages; idx++ {
			_, pageLines, err := readPage(idx)
			if err == nil {
				recentLines = append(recentLines, pageLines...)
			}
		}
	}

	c.processSyslogLines(recentLines)
	c.mu.Lock()
	c.syslogScrapeSuccess = 1
	c.mu.Unlock()
}

func (c *DecoWebCollector) RegisterMetrics(meter metric.Meter) error {
	webSuccessGauge, err := meter.Float64ObservableGauge(
		"deco_web_scrape_success",
		metric.WithDescription("Whether the authenticated Deco Web API scrape succeeded (1 = yes, 0 = no)"),
	)
	if err != nil {
		return err
	}
	cpuGauge, err := meter.Float64ObservableGauge(
		"deco_cpu_usage_percent",
		metric.WithDescription("Main Deco BE63 CPU utilization percentage (0-100)"),
	)
	if err != nil {
		return err
	}
	memGauge, err := meter.Float64ObservableGauge(
		"deco_memory_usage_percent",
		metric.WithDescription("Main Deco BE63 memory utilization percentage (0-100)"),
	)
	if err != nil {
		return err
	}
	nodesTotalGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_nodes_total",
		metric.WithDescription("Total configured Deco mesh nodes"),
	)
	if err != nil {
		return err
	}
	nodesOnlineGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_nodes_online",
		metric.WithDescription("Number of online Deco mesh nodes"),
	)
	if err != nil {
		return err
	}
	nodeOnlineGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_online",
		metric.WithDescription("Per-node Deco mesh online state (1 = online, 0 = offline)"),
	)
	if err != nil {
		return err
	}
	nodeSignalGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_signal_level",
		metric.WithDescription("Per-node Deco mesh wireless backhaul signal level (0-3)"),
	)
	if err != nil {
		return err
	}
	nodeSignalDBmGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_signal_dbm",
		metric.WithDescription("Per-node Deco mesh wireless backhaul RSSI in dBm"),
	)
	if err != nil {
		return err
	}
	nodeBackhaulRxGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_backhaul_rx_mbps",
		metric.WithDescription("Per-node Deco mesh wireless backhaul RX PHY link rate in Mbps"),
	)
	if err != nil {
		return err
	}
	nodeBackhaulTxGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_backhaul_tx_mbps",
		metric.WithDescription("Per-node Deco mesh wireless backhaul TX PHY link rate in Mbps"),
	)
	if err != nil {
		return err
	}
	nodeClientsOnlineGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_clients_online",
		metric.WithDescription("Online clients currently attached to a specific Deco mesh node"),
	)
	if err != nil {
		return err
	}
	nodeTrafficDownGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_traffic_down_mbps",
		metric.WithDescription("Aggregate live download traffic (Mbps) of clients attached to a Deco mesh node"),
	)
	if err != nil {
		return err
	}
	nodeTrafficUpGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_traffic_up_mbps",
		metric.WithDescription("Aggregate live upload traffic (Mbps) of clients attached to a Deco mesh node"),
	)
	if err != nil {
		return err
	}
	nodeBackhaulUtilGauge, err := meter.Float64ObservableGauge(
		"deco_mesh_node_backhaul_util_percent",
		metric.WithDescription("Estimated wireless backhaul utilization percentage for satellite Deco mesh nodes"),
	)
	if err != nil {
		return err
	}
	clientsOnlineGauge, err := meter.Float64ObservableGauge(
		"deco_clients_online",
		metric.WithDescription("Total currently online clients on Deco network"),
	)
	if err != nil {
		return err
	}
	clientsTotalGauge, err := meter.Float64ObservableGauge(
		"deco_clients_total",
		metric.WithDescription("Total clients reported by Deco network"),
	)
	if err != nil {
		return err
	}
	clientsByConnGauge, err := meter.Float64ObservableGauge(
		"deco_clients_by_connection",
		metric.WithDescription("Online clients grouped by connection type (Wired, 2.4GHz, 5GHz, 6GHz, MLO)"),
	)
	if err != nil {
		return err
	}
	totalDownGauge, err := meter.Float64ObservableGauge(
		"deco_clients_total_down_kbps",
		metric.WithDescription("Aggregate real-time client download rate reported by Deco (KB/s)"),
	)
	if err != nil {
		return err
	}
	totalUpGauge, err := meter.Float64ObservableGauge(
		"deco_clients_total_up_kbps",
		metric.WithDescription("Aggregate real-time client upload rate reported by Deco (KB/s)"),
	)
	if err != nil {
		return err
	}
	clientDownGauge, err := meter.Float64ObservableGauge(
		"deco_client_down_kbps",
		metric.WithDescription("Per-client real-time download rate reported by Deco (KB/s)"),
	)
	if err != nil {
		return err
	}
	clientUpGauge, err := meter.Float64ObservableGauge(
		"deco_client_up_kbps",
		metric.WithDescription("Per-client real-time upload rate reported by Deco (KB/s)"),
	)
	if err != nil {
		return err
	}
	clientOnlineGauge, err := meter.Float64ObservableGauge(
		"deco_client_online",
		metric.WithDescription("Per-client online status on Deco network (1 = online, 0 = offline)"),
	)
	if err != nil {
		return err
	}
	clientRxBytesCounter, err := meter.Float64ObservableCounter(
		"deco_client_rx_bytes_total",
		metric.WithDescription("Estimated cumulative bytes downloaded per client (integrated from Deco real-time Kbps)"),
	)
	if err != nil {
		return err
	}
	clientTxBytesCounter, err := meter.Float64ObservableCounter(
		"deco_client_tx_bytes_total",
		metric.WithDescription("Estimated cumulative bytes uploaded per client (integrated from Deco real-time Kbps)"),
	)
	if err != nil {
		return err
	}

	// Client transition & Deco syslog stability counters (exposed as monotonic gauges/counters)
	clientDisconnectsCounter, err := meter.Float64ObservableCounter(
		"deco_client_disconnects_total",
		metric.WithDescription("Cumulative client online-to-offline transitions observed via Deco client_list"),
	)
	if err != nil {
		return err
	}
	clientReconnectsCounter, err := meter.Float64ObservableCounter(
		"deco_client_reconnects_total",
		metric.WithDescription("Cumulative client offline-to-online transitions observed via Deco client_list"),
	)
	if err != nil {
		return err
	}
	clientBandChangesCounter, err := meter.Float64ObservableCounter(
		"deco_client_band_changes_total",
		metric.WithDescription("Cumulative client Wi-Fi band/connection switches observed via Deco client_list"),
	)
	if err != nil {
		return err
	}
	clientFlapsCounter, err := meter.Float64ObservableCounter(
		"deco_client_flaps_total",
		metric.WithDescription("Cumulative disconnect, reconnect, or band-switch events per client"),
	)
	if err != nil {
		return err
	}
	syslogAssocCounter, err := meter.Float64ObservableCounter(
		"deco_syslog_client_assoc_events_total",
		metric.WithDescription("Cumulative wireless client associate/disassociate events in Deco syslogs"),
	)
	if err != nil {
		return err
	}
	syslogDisconnCounter, err := meter.Float64ObservableCounter(
		"deco_syslog_client_disconnects_total",
		metric.WithDescription("Cumulative client disconnect events in Deco syslogs"),
	)
	if err != nil {
		return err
	}
	syslogDHCPCounter, err := meter.Float64ObservableCounter(
		"deco_syslog_dhcp_acks_total",
		metric.WithDescription("Cumulative DHCP ACK renewals in Deco syslogs"),
	)
	if err != nil {
		return err
	}
	syslogARPCounter, err := meter.Float64ObservableCounter(
		"deco_syslog_arp_misses_total",
		metric.WithDescription("Cumulative ARP table miss warnings in Deco syslogs"),
	)
	if err != nil {
		return err
	}
	syslogWANErrCounter, err := meter.Float64ObservableCounter(
		"deco_syslog_wan_errors_total",
		metric.WithDescription("Cumulative WAN/DFS/link-down warning events in Deco syslogs"),
	)
	if err != nil {
		return err
	}
	syslogSuccessGauge, err := meter.Float64ObservableGauge(
		"deco_syslog_scrape_success",
		metric.WithDescription("Whether the latest Deco syslog health scrape succeeded (1 = yes, 0 = no)"),
	)
	if err != nil {
		return err
	}

	_, err = meter.RegisterCallback(func(ctx context.Context, obs metric.Observer) error {
		c.mu.RLock()
		defer c.mu.RUnlock()

		obs.ObserveFloat64(webSuccessGauge, c.scrapeSuccess)
		if c.scrapeSuccess == 0 {
			return nil
		}

		obs.ObserveFloat64(cpuGauge, c.cpuPercent)
		obs.ObserveFloat64(memGauge, c.memPercent)

		onlineNodes := 0
		for _, n := range c.nodes {
			val := 0.0
			if n.Online {
				val = 1.0
				onlineNodes++
			}
			obs.ObserveFloat64(nodeOnlineGauge, val, metric.WithAttributes(
				attribute.String("name", n.Name),
				attribute.String("role", n.Role),
				attribute.String("model", n.Model),
				attribute.String("mac", n.MAC),
				attribute.String("ip", n.IP),
				attribute.String("firmware", n.Firmware),
				attribute.String("connection", n.ConnectionType),
			))
			if n.Signal2G != nil {
				obs.ObserveFloat64(nodeSignalGauge, *n.Signal2G, metric.WithAttributes(
					attribute.String("name", n.Name),
					attribute.String("mac", n.MAC),
					attribute.String("band", "2.4GHz"),
				))
			}
			if n.Signal5G != nil {
				obs.ObserveFloat64(nodeSignalGauge, *n.Signal5G, metric.WithAttributes(
					attribute.String("name", n.Name),
					attribute.String("mac", n.MAC),
					attribute.String("band", "5GHz"),
				))
			}
			if n.Signal6G != nil {
				obs.ObserveFloat64(nodeSignalGauge, *n.Signal6G, metric.WithAttributes(
					attribute.String("name", n.Name),
					attribute.String("mac", n.MAC),
					attribute.String("band", "6GHz"),
				))
			}
			for band, dbm := range n.SignalDBm {
				obs.ObserveFloat64(nodeSignalDBmGauge, dbm, metric.WithAttributes(
					attribute.String("name", n.Name),
					attribute.String("mac", n.MAC),
					attribute.String("band", band),
				))
			}
			for band, mbps := range n.BackhaulRxMbps {
				obs.ObserveFloat64(nodeBackhaulRxGauge, mbps, metric.WithAttributes(
					attribute.String("name", n.Name),
					attribute.String("mac", n.MAC),
					attribute.String("band", band),
				))
			}
			for band, mbps := range n.BackhaulTxMbps {
				obs.ObserveFloat64(nodeBackhaulTxGauge, mbps, metric.WithAttributes(
					attribute.String("name", n.Name),
					attribute.String("mac", n.MAC),
					attribute.String("band", band),
				))
			}
			nodeTrafficAttrs := metric.WithAttributes(
				attribute.String("name", n.Name),
				attribute.String("role", n.Role),
				attribute.String("mac", n.MAC),
			)
			obs.ObserveFloat64(nodeClientsOnlineGauge, float64(n.ClientsOnline), nodeTrafficAttrs)
			obs.ObserveFloat64(nodeTrafficDownGauge, n.TrafficDownMbps, nodeTrafficAttrs)
			obs.ObserveFloat64(nodeTrafficUpGauge, n.TrafficUpMbps, nodeTrafficAttrs)
			if !strings.EqualFold(n.Role, "master") {
				obs.ObserveFloat64(nodeBackhaulUtilGauge, n.BackhaulUtilPct, metric.WithAttributes(
					attribute.String("name", n.Name),
					attribute.String("mac", n.MAC),
				))
			}
		}
		obs.ObserveFloat64(nodesTotalGauge, float64(len(c.nodes)))
		obs.ObserveFloat64(nodesOnlineGauge, float64(onlineNodes))

		byConn := make(map[string]int)
		onlineClients := 0
		var totalDown, totalUp float64
		for _, cl := range c.clients {
			attrs := metric.WithAttributes(
				attribute.String("name", cl.Name),
				attribute.String("mac", cl.MAC),
				attribute.String("ip", cl.IP),
				attribute.String("connection", cl.ConnectionType),
				attribute.String("client_type", cl.ClientType),
			)
			if cl.Online {
				onlineClients++
				byConn[cl.ConnectionType]++
				totalDown += cl.DownKbps
				totalUp += cl.UpKbps
				obs.ObserveFloat64(clientOnlineGauge, 1, attrs)
				obs.ObserveFloat64(clientDownGauge, cl.DownKbps, attrs)
				obs.ObserveFloat64(clientUpGauge, cl.UpKbps, attrs)
			} else {
				obs.ObserveFloat64(clientOnlineGauge, 0, attrs)
			}
		}

		obs.ObserveFloat64(clientsTotalGauge, float64(len(c.clients)))
		obs.ObserveFloat64(clientsOnlineGauge, float64(onlineClients))
		obs.ObserveFloat64(totalDownGauge, totalDown)
		obs.ObserveFloat64(totalUpGauge, totalUp)

		for conn, count := range byConn {
			obs.ObserveFloat64(clientsByConnGauge, float64(count), metric.WithAttributes(
				attribute.String("connection", conn),
			))
		}

		// Stability & syslog counters
		obs.ObserveFloat64(clientDisconnectsCounter, c.clientDisconnects)
		obs.ObserveFloat64(clientReconnectsCounter, c.clientReconnects)
		obs.ObserveFloat64(clientBandChangesCounter, c.clientBandChanges)
		for _, fl := range c.clientFlaps {
			obs.ObserveFloat64(clientFlapsCounter, fl.Count, metric.WithAttributes(
				attribute.String("name", fl.Name),
				attribute.String("mac", fl.MAC),
				attribute.String("reason", fl.Reason),
			))
		}
		for _, bs := range c.clientBytes {
			byteAttrs := metric.WithAttributes(
				attribute.String("name", bs.Name),
				attribute.String("mac", bs.MAC),
			)
			obs.ObserveFloat64(clientRxBytesCounter, bs.RxBytes, byteAttrs)
			obs.ObserveFloat64(clientTxBytesCounter, bs.TxBytes, byteAttrs)
		}
		obs.ObserveFloat64(syslogAssocCounter, c.syslogClientAssoc)
		obs.ObserveFloat64(syslogDisconnCounter, c.syslogClientDisconn)
		obs.ObserveFloat64(syslogDHCPCounter, c.syslogDHCPAcks)
		obs.ObserveFloat64(syslogARPCounter, c.syslogARPMisses)
		obs.ObserveFloat64(syslogWANErrCounter, c.syslogWANEssErrors)
		obs.ObserveFloat64(syslogSuccessGauge, c.syslogScrapeSuccess)

		return nil
	},
		webSuccessGauge, cpuGauge, memGauge,
		nodesTotalGauge, nodesOnlineGauge, nodeOnlineGauge,
		nodeSignalGauge, nodeSignalDBmGauge, nodeBackhaulRxGauge, nodeBackhaulTxGauge,
		nodeClientsOnlineGauge, nodeTrafficDownGauge, nodeTrafficUpGauge, nodeBackhaulUtilGauge,
		clientsOnlineGauge, clientsTotalGauge, clientsByConnGauge,
		totalDownGauge, totalUpGauge, clientDownGauge, clientUpGauge, clientOnlineGauge,
		clientRxBytesCounter, clientTxBytesCounter,
		clientDisconnectsCounter, clientReconnectsCounter, clientBandChangesCounter, clientFlapsCounter,
		syslogAssocCounter, syslogDisconnCounter, syslogDHCPCounter, syslogARPCounter, syslogWANErrCounter, syslogSuccessGauge,
	)

	return err
}
