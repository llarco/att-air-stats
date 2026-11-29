package collector

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
)

type AttAirCollector struct {
	mu           sync.RWMutex
	client       *http.Client
	baseURL      string
	passwordPath string

	// Cached cellular values
	cellScrapeSuccess float64
	rsrp              float64
	rsrq              float64
	sinr              float64
	ranMode           float64 // 1=NR SA, 2=NR NSA, 3=LTE, 0=Other
	attachStatus      float64 // 1=Attached, 0=Other
	rrcStatus         float64 // 1=Connected, 0=Other
	simStatus         float64 // 1=Ok, 0=Other
}

func NewAttAirCollector(baseURL, passwordPath string) *AttAirCollector {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{
		Jar:     jar,
		Timeout: 4 * time.Second,
	}

	return &AttAirCollector{
		client:       client,
		baseURL:      strings.TrimSuffix(baseURL, "/"),
		passwordPath: passwordPath,
	}
}

func (c *AttAirCollector) RunCellularLoop(ctx context.Context, interval time.Duration) {
	c.initSession()

	log.Println("Starting initial AT&T Cellular scrape...")
	c.scrapeCellular()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.scrapeCellular()
		}
	}
}

func (c *AttAirCollector) initSession() {
	log.Println("Initializing AT&T session...")
	resp, err := c.client.Get(c.baseURL + "/")
	if err != nil {
		log.Printf("Failed to initialize session: %v", err)
		return
	}
	resp.Body.Close()
}

func (c *AttAirCollector) scrapeCellular() {
	var rsrp, rsrq, sinr, ranMode, attachStatus, rrcStatus, simStatus float64
	success := 0.0

	defer func() {
		c.mu.Lock()
		c.cellScrapeSuccess = success
		c.rsrp = rsrp
		c.rsrq = rsrq
		c.sinr = sinr
		c.ranMode = ranMode
		c.attachStatus = attachStatus
		c.rrcStatus = rrcStatus
		c.simStatus = simStatus
		c.mu.Unlock()
	}()

	urlStr := c.baseURL + "/cgi-bin/mobilitystat.ha"
	resp, err := c.client.Get(urlStr)
	if err != nil {
		log.Printf("Failed to fetch mobility stats: %v", err)
		return
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	body := string(bodyBytes)

	if strings.Contains(body, "Access Code Required") || strings.Contains(body, "Device Access Code") {
		log.Println("AT&T gateway requires authentication. Attempting login...")
		
		nonceMatch := regexp.MustCompile(`name="nonce"\s+value="([0-9a-fA-F]+)"`).FindStringSubmatch(body)
		if len(nonceMatch) < 2 {
			nonceMatch = regexp.MustCompile(`value="([0-9a-fA-F]+)"\s+name="nonce"`).FindStringSubmatch(body)
		}
		if len(nonceMatch) < 2 {
			log.Println("Could not find nonce for AT&T gateway login")
			return
		}
		nonce := nonceMatch[1]

		passwordBytes, err := os.ReadFile(c.passwordPath)
		if err != nil {
			log.Printf("Failed to read AT&T access code file at %s: %v", c.passwordPath, err)
			return
		}
		password := strings.TrimSpace(string(passwordBytes))

		hasher := md5.New()
		hasher.Write([]byte(password + nonce))
		hashpassword := hex.EncodeToString(hasher.Sum(nil))

		form := url.Values{}
		form.Add("nonce", nonce)
		form.Add("password", strings.Repeat("*", len(password)))
		form.Add("hashpassword", hashpassword)
		form.Add("Continue", "Continue")

		req, err := http.NewRequest("POST", c.baseURL+"/cgi-bin/login.ha", strings.NewReader(form.Encode()))
		if err != nil {
			log.Printf("Failed to create login request: %v", err)
			return
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		respPost, err := c.client.Do(req)
		if err != nil {
			log.Printf("POST login to AT&T gateway failed: %v", err)
			return
		}
		respPost.Body.Close()

		resp, err = c.client.Get(urlStr)
		if err != nil {
			log.Printf("Failed to fetch mobility stats after login: %v", err)
			return
		}
		defer resp.Body.Close()

		bodyBytes, err = io.ReadAll(resp.Body)
		if err != nil {
			return
		}
		body = string(bodyBytes)
	}

	if strings.Contains(body, "Access Code Required") {
		log.Println("AT&T authentication failed: still showing Access Code Required")
		return
	}

	success = 1.0

	if match := regexp.MustCompile(`RSRP</th>\s*<td[^>]*>(-?[0-9]+)</td>`).FindStringSubmatch(body); len(match) > 1 {
		rsrp, _ = strconv.ParseFloat(match[1], 64)
	}
	if match := regexp.MustCompile(`RSRQ</th>\s*<td[^>]*>(-?[0-9]+)</td>`).FindStringSubmatch(body); len(match) > 1 {
		rsrq, _ = strconv.ParseFloat(match[1], 64)
	}
	if match := regexp.MustCompile(`SINR</th>\s*<td[^>]*>(-?[0-9]+)</td>`).FindStringSubmatch(body); len(match) > 1 {
		sinr, _ = strconv.ParseFloat(match[1], 64)
	}

	if match := regexp.MustCompile(`RAN Mode</th>\s*<td[^>]*>([^<]+)</td>`).FindStringSubmatch(body); len(match) > 1 {
		modeStr := strings.TrimSpace(match[1])
		switch modeStr {
		case "NR SA":
			ranMode = 1.0
		case "NR NSA":
			ranMode = 2.0
		case "LTE":
			ranMode = 3.0
		default:
			ranMode = 0.0
		}
	}

	if match := regexp.MustCompile(`Attach Status</th>\s*<td[^>]*>([^<]+)</td>`).FindStringSubmatch(body); len(match) > 1 {
		statusStr := strings.TrimSpace(match[1])
		if strings.ToLower(statusStr) == "attached" {
			attachStatus = 1.0
		}
	}

	if match := regexp.MustCompile(`RRC Status</th>\s*<td[^>]*>([^<]+)</td>`).FindStringSubmatch(body); len(match) > 1 {
		statusStr := strings.TrimSpace(match[1])
		if strings.ToLower(statusStr) == "connected" {
			rrcStatus = 1.0
		}
	}

	if match := regexp.MustCompile(`SIM Status</th>\s*<td[^>]*>([^<]+)</td>`).FindStringSubmatch(body); len(match) > 1 {
		statusStr := strings.TrimSpace(match[1])
		if strings.ToLower(statusStr) == "ok" {
			simStatus = 1.0
		}
	}

	log.Printf("AT&T Cellular stats updated: RSRP=%.0f, RSRQ=%.0f, SINR=%.0f, RANMode=%.0f", rsrp, rsrq, sinr, ranMode)
}

func (c *AttAirCollector) RegisterMetrics(meter metric.Meter) error {
	// 1. Define broadband gauges
	scrapeSuccessGauge, err := meter.Float64ObservableGauge(
		"att_broadband_scrape_success",
		metric.WithDescription("Whether scraping AT&T broadband stats was successful (1 = yes, 0 = no)"),
	)
	if err != nil {
		return err
	}

	connUpGauge, err := meter.Float64ObservableGauge(
		"att_broadband_connection_up",
		metric.WithDescription("Whether AT&T Broadband Connection is Up (1 = yes, 0 = no)"),
	)
	if err != nil {
		return err
	}

	rxPacketsGauge, err := meter.Float64ObservableGauge("att_broadband_rx_packets", metric.WithDescription("Received packets on WAN interface"))
	if err != nil {
		return err
	}
	txPacketsGauge, err := meter.Float64ObservableGauge("att_broadband_tx_packets", metric.WithDescription("Transmitted packets on WAN interface"))
	if err != nil {
		return err
	}
	rxBytesGauge, err := meter.Float64ObservableGauge("att_broadband_rx_bytes", metric.WithDescription("Received bytes on WAN interface"))
	if err != nil {
		return err
	}
	txBytesGauge, err := meter.Float64ObservableGauge("att_broadband_tx_bytes", metric.WithDescription("Transmitted bytes on WAN interface"))
	if err != nil {
		return err
	}
	rxDropsGauge, err := meter.Float64ObservableGauge("att_broadband_rx_drops", metric.WithDescription("Received dropped packets on WAN interface"))
	if err != nil {
		return err
	}
	txDropsGauge, err := meter.Float64ObservableGauge("att_broadband_tx_drops", metric.WithDescription("Transmitted dropped packets on WAN interface"))
	if err != nil {
		return err
	}
	rxErrorsGauge, err := meter.Float64ObservableGauge("att_broadband_rx_errors", metric.WithDescription("Received error packets on WAN interface"))
	if err != nil {
		return err
	}
	txErrorsGauge, err := meter.Float64ObservableGauge("att_broadband_tx_errors", metric.WithDescription("Transmitted error packets on WAN interface"))
	if err != nil {
		return err
	}

	// 2. Define cellular gauges
	rsrpGauge, err := meter.Float64ObservableGauge("att_cellular_rsrp_dbm", metric.WithDescription("Serving cell Reference Signal Received Power in dBm"))
	if err != nil {
		return err
	}
	rsrqGauge, err := meter.Float64ObservableGauge("att_cellular_rsrq_db", metric.WithDescription("Serving cell Reference Signal Received Quality in dB"))
	if err != nil {
		return err
	}
	sinrGauge, err := meter.Float64ObservableGauge("att_cellular_sinr_db", metric.WithDescription("Serving cell Signal to Interference-plus-Noise Ratio in dB"))
	if err != nil {
		return err
	}
	ranModeGauge, err := meter.Float64ObservableGauge("att_cellular_ran_mode", metric.WithDescription("Radio Access Network Mode (1=NR SA, 2=NR NSA, 3=LTE, 0=Other)"))
	if err != nil {
		return err
	}
	attachStatusGauge, err := meter.Float64ObservableGauge("att_cellular_attach_status", metric.WithDescription("Cellular Network Attach Status (1=Attached, 0=Other)"))
	if err != nil {
		return err
	}
	rrcStatusGauge, err := meter.Float64ObservableGauge("att_cellular_rrc_status", metric.WithDescription("Radio Resource Control Status (1=Connected, 0=Other)"))
	if err != nil {
		return err
	}
	simStatusGauge, err := meter.Float64ObservableGauge("att_cellular_sim_status", metric.WithDescription("SIM Card Status (1=Ok, 0=Other)"))
	if err != nil {
		return err
	}

	// 3. Register unified callback
	_, err = meter.RegisterCallback(func(ctx context.Context, obs metric.Observer) error {
		// Scrape broadband statistics
		urlStr := c.baseURL + "/cgi-bin/broadbandstatistics.ha"
		resp, err := c.client.Get(urlStr)
		if err != nil {
			log.Printf("Failed to fetch broadband stats: %v", err)
			obs.ObserveFloat64(scrapeSuccessGauge, 0)
		} else {
			defer resp.Body.Close()
			bodyBytes, err := io.ReadAll(resp.Body)
			if err != nil {
				log.Printf("Failed to read broadband stats: %v", err)
				obs.ObserveFloat64(scrapeSuccessGauge, 0)
			} else {
				body := string(bodyBytes)
				obs.ObserveFloat64(scrapeSuccessGauge, 1)

				isUp := 0.0
				if match := regexp.MustCompile(`Broadband Connection</th>\s*<td[^>]*>\s*([a-zA-Z]+)\s*</td>`).FindStringSubmatch(body); len(match) > 1 {
					if strings.ToLower(match[1]) == "up" {
						isUp = 1.0
					}
				}
				obs.ObserveFloat64(connUpGauge, isUp)

				parseGauge := func(regexStr string, g metric.Float64ObservableGauge) {
					if match := regexp.MustCompile(regexStr).FindStringSubmatch(body); len(match) > 1 {
						if val, err := strconv.ParseFloat(match[1], 64); err == nil {
							obs.ObserveFloat64(g, val)
						}
					}
				}

				parseGauge(`Receive Packets</th>\s*<td>([0-9]+)</td>`, rxPacketsGauge)
				parseGauge(`Transmit Packets</th>\s*<td>([0-9]+)</td>`, txPacketsGauge)
				parseGauge(`Receive Bytes</th>\s*<td>([0-9]+)</td>`, rxBytesGauge)
				parseGauge(`Transmit Bytes</th>\s*<td>([0-9]+)</td>`, txBytesGauge)
				parseGauge(`Receive Drops</th>\s*<td>([0-9]+)</td>`, rxDropsGauge)
				parseGauge(`Transmit Drops</th>\s*<td>([0-9]+)</td>`, txDropsGauge)
				parseGauge(`Receive Errors</th>\s*<td>([0-9]+)</td>`, rxErrorsGauge)
				parseGauge(`Transmit Errors</th>\s*<td>([0-9]+)</td>`, txErrorsGauge)
			}
		}

		// Scrape cellular metrics from background cache
		c.mu.RLock()
		defer c.mu.RUnlock()

		obs.ObserveFloat64(rsrpGauge, c.rsrp)
		obs.ObserveFloat64(rsrqGauge, c.rsrq)
		obs.ObserveFloat64(sinrGauge, c.sinr)
		obs.ObserveFloat64(ranModeGauge, c.ranMode)
		obs.ObserveFloat64(attachStatusGauge, c.attachStatus)
		obs.ObserveFloat64(rrcStatusGauge, c.rrcStatus)
		obs.ObserveFloat64(simStatusGauge, c.simStatus)

		return nil
	}, scrapeSuccessGauge, connUpGauge, rxPacketsGauge, txPacketsGauge, rxBytesGauge, txBytesGauge, rxDropsGauge, txDropsGauge, rxErrorsGauge, txErrorsGauge,
		rsrpGauge, rsrqGauge, sinrGauge, ranModeGauge, attachStatusGauge, rrcStatusGauge, simStatusGauge)

	return err
}
