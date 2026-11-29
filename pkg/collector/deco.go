package collector

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type DecoStatus struct {
	Online           bool
	UptimeSeconds    float64
	PhysicalLink     bool
	RxBytes          float64
	TxBytes          float64
	RxPackets        float64
	TxPackets        float64
	ExternalIP       string
	NATEnabled       bool
	LastConnError    string
	PortMappingCount int
}

type DecoCollector struct {
	mu           sync.RWMutex
	descURL      string
	client       *http.Client
	ipConnURL    string
	cmnIfURL     string
	lastDiscovered time.Time
}

func NewDecoCollector(descURL string) *DecoCollector {
	if descURL == "" {
		descURL = "http://192.168.68.1:1900/nkizz/rootDesc.xml"
	}
	return &DecoCollector{
		descURL: descURL,
		client: &http.Client{
			Timeout: 4 * time.Second,
		},
	}
}

func (c *DecoCollector) discover(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	loc := c.descURL
	if loc == "" {
		// Fallback to SSDP unicast discovery
		raddr, err := net.ResolveUDPAddr("udp4", "192.168.68.1:1900")
		if err == nil {
			conn, err := net.DialUDP("udp4", nil, raddr)
			if err == nil {
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				msg := "M-SEARCH * HTTP/1.1\r\n" +
					"HOST: 239.255.255.250:1900\r\n" +
					"MAN: \"ssdp:discover\"\r\n" +
					"MX: 2\r\n" +
					"ST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n"
				_, _ = conn.Write([]byte(msg))

				buf := make([]byte, 2048)
				n, _, err := conn.ReadFrom(buf)
				_ = conn.Close()
				if err == nil && n > 0 {
					locRe := regexp.MustCompile(`(?i)LOCATION:\s*([^\r\n]+)`)
					if matches := locRe.FindSubmatch(buf[:n]); len(matches) > 1 {
						loc = strings.TrimSpace(string(matches[1]))
					}
				}
			}
		}
	}

	if loc == "" {
		loc = "http://192.168.68.1:1900/nkizz/rootDesc.xml"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc, nil)
	if err != nil {
		return fmt.Errorf("failed to create rootDesc request: %w", err)
	}
	req.Host = "192.168.68.1:1900"
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to fetch rootDesc from %s: %w", loc, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("rootDesc fetch returned status %d", resp.StatusCode)
	}

	baseURL, err := url.Parse(loc)
	if err != nil {
		return fmt.Errorf("invalid base url %s: %w", loc, err)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read rootDesc body: %w", err)
	}

	var ipConn, cmnIf string
	d := xml.NewDecoder(bytes.NewReader(body))
	type Service struct {
		ServiceType string `xml:"serviceType"`
		ControlURL  string `xml:"controlURL"`
	}

	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch elem := tok.(type) {
		case xml.StartElement:
			if elem.Name.Local == "service" {
				var s Service
				if err := d.DecodeElement(&s, &elem); err == nil {
					if strings.Contains(s.ServiceType, "WANIPConnection") {
						ipConn = s.ControlURL
					} else if strings.Contains(s.ServiceType, "WANCommonInterfaceConfig") {
						cmnIf = s.ControlURL
					}
				}
			}
		}
	}

	if ipConn == "" || cmnIf == "" {
		return fmt.Errorf("failed to locate services in rootDesc: ipConn=%s, cmnIf=%s", ipConn, cmnIf)
	}

	ipConnParsed, err := url.Parse(ipConn)
	if err != nil {
		return err
	}
	cmnIfParsed, err := url.Parse(cmnIf)
	if err != nil {
		return err
	}

	c.ipConnURL = baseURL.ResolveReference(ipConnParsed).String()
	c.cmnIfURL = baseURL.ResolveReference(cmnIfParsed).String()
	c.lastDiscovered = time.Now()
	log.Printf("Discovered Deco BE63 endpoints: IPConn=%s, CmnIfCfg=%s", c.ipConnURL, c.cmnIfURL)
	return nil
}

func (c *DecoCollector) soapCall(ctx context.Context, endpoint, serviceType, action string) (string, error) {
	return c.soapCallWithArgs(ctx, endpoint, serviceType, action, "")
}

func (c *DecoCollector) soapCallWithArgs(ctx context.Context, endpoint, serviceType, action, argsXML string) (string, error) {
	envelope := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
<s:Body>
<u:%s xmlns:u="%s">%s</u:%s>
</s:Body>
</s:Envelope>`, action, serviceType, argsXML, action)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewBufferString(envelope))
	if err != nil {
		return "", err
	}
	req.Host = "192.168.68.1:1900"
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", fmt.Sprintf(`"%s#%s"`, serviceType, action))

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("SOAP %s returned HTTP %d: %s", action, resp.StatusCode, string(body))
	}

	return string(body), nil
}

func parseTagValue(xmlData, tag string) string {
	re := regexp.MustCompile(fmt.Sprintf(`<%s>([^<]+)</%s>`, tag, tag))
	matches := re.FindStringSubmatch(xmlData)
	if len(matches) > 1 {
		return strings.TrimSpace(matches[1])
	}
	return ""
}

func parseTagFloat(xmlData, tag string) float64 {
	valStr := parseTagValue(xmlData, tag)
	if valStr == "" {
		return 0
	}
	val, err := strconv.ParseFloat(valStr, 64)
	if err != nil {
		return 0
	}
	return val
}

func (c *DecoCollector) Scrape(ctx context.Context) (DecoStatus, error) {
	c.mu.RLock()
	ipConn := c.ipConnURL
	cmnIf := c.cmnIfURL
	c.mu.RUnlock()

	if ipConn == "" || cmnIf == "" {
		if err := c.discover(ctx); err != nil {
			return DecoStatus{}, err
		}
		c.mu.RLock()
		ipConn = c.ipConnURL
		cmnIf = c.cmnIfURL
		c.mu.RUnlock()
	}

	var status DecoStatus

	// 1. GetStatusInfo (WANIPConnection)
	statusXml, err := c.soapCall(ctx, ipConn, "urn:schemas-upnp-org:service:WANIPConnection:1", "GetStatusInfo")
	if err != nil {
		// Rediscover on next attempt
		c.mu.Lock()
		c.ipConnURL = ""
		c.cmnIfURL = ""
		c.mu.Unlock()
		return DecoStatus{}, fmt.Errorf("GetStatusInfo failed: %w", err)
	}

	connStatus := parseTagValue(statusXml, "NewConnectionStatus")
	status.Online = strings.EqualFold(connStatus, "Connected")
	status.UptimeSeconds = parseTagFloat(statusXml, "NewUptime")
	status.LastConnError = parseTagValue(statusXml, "NewLastConnectionError")

	// 2. GetCommonLinkProperties (WANCommonInterfaceConfig)
	linkXml, err := c.soapCall(ctx, cmnIf, "urn:schemas-upnp-org:service:WANCommonInterfaceConfig:1", "GetCommonLinkProperties")
	if err == nil {
		linkStatus := parseTagValue(linkXml, "NewPhysicalLinkStatus")
		status.PhysicalLink = strings.EqualFold(linkStatus, "Up")
	}

	// 3. Traffic statistics (WANCommonInterfaceConfig)
	if rxXml, err := c.soapCall(ctx, cmnIf, "urn:schemas-upnp-org:service:WANCommonInterfaceConfig:1", "GetTotalBytesReceived"); err == nil {
		status.RxBytes = parseTagFloat(rxXml, "NewTotalBytesReceived")
	}
	if txXml, err := c.soapCall(ctx, cmnIf, "urn:schemas-upnp-org:service:WANCommonInterfaceConfig:1", "GetTotalBytesSent"); err == nil {
		status.TxBytes = parseTagFloat(txXml, "NewTotalBytesSent")
	}
	if rxPktXml, err := c.soapCall(ctx, cmnIf, "urn:schemas-upnp-org:service:WANCommonInterfaceConfig:1", "GetTotalPacketsReceived"); err == nil {
		status.RxPackets = parseTagFloat(rxPktXml, "NewTotalPacketsReceived")
	}
	if txPktXml, err := c.soapCall(ctx, cmnIf, "urn:schemas-upnp-org:service:WANCommonInterfaceConfig:1", "GetTotalPacketsSent"); err == nil {
		status.TxPackets = parseTagFloat(txPktXml, "NewTotalPacketsSent")
	}

	// 4. External IP, NAT status, and active UPnP port mappings (WANIPConnection)
	if extIPXml, err := c.soapCall(ctx, ipConn, "urn:schemas-upnp-org:service:WANIPConnection:1", "GetExternalIPAddress"); err == nil {
		status.ExternalIP = parseTagValue(extIPXml, "NewExternalIPAddress")
	}
	if natXml, err := c.soapCall(ctx, ipConn, "urn:schemas-upnp-org:service:WANIPConnection:1", "GetNATRSIPStatus"); err == nil {
		natVal := parseTagValue(natXml, "NewNATEnabled")
		status.NATEnabled = natVal == "1" || strings.EqualFold(natVal, "true")
	}
	for i := 0; i < 128; i++ {
		args := fmt.Sprintf("<NewPortMappingIndex>%d</NewPortMappingIndex>", i)
		if _, err := c.soapCallWithArgs(ctx, ipConn, "urn:schemas-upnp-org:service:WANIPConnection:1", "GetGenericPortMappingEntry", args); err != nil {
			break
		}
		status.PortMappingCount++
	}

	return status, nil
}

func RegisterDecoMetrics(meter metric.Meter, descURL string) error {
	uptimeGauge, err := meter.Float64ObservableGauge(
		"deco_uptime_seconds",
		metric.WithDescription("Uptime of the Deco BE63 router in seconds"),
	)
	if err != nil {
		return err
	}

	onlineGauge, err := meter.Float64ObservableGauge(
		"deco_wan_online",
		metric.WithDescription("Whether Deco BE63 WAN is online (1 = online, 0 = offline)"),
	)
	if err != nil {
		return err
	}

	wanLinkGauge, err := meter.Float64ObservableGauge(
		"deco_wan_link",
		metric.WithDescription("Whether Deco BE63 physical WAN link is up (1 = up, 0 = down)"),
	)
	if err != nil {
		return err
	}

	rxBytesGauge, err := meter.Float64ObservableGauge(
		"deco_wan_rx_bytes",
		metric.WithDescription("Total bytes received on Deco BE63 WAN"),
	)
	if err != nil {
		return err
	}

	txBytesGauge, err := meter.Float64ObservableGauge(
		"deco_wan_tx_bytes",
		metric.WithDescription("Total bytes sent on Deco BE63 WAN"),
	)
	if err != nil {
		return err
	}

	rxPacketsGauge, err := meter.Float64ObservableGauge(
		"deco_wan_rx_packets",
		metric.WithDescription("Total packets received on Deco BE63 WAN"),
	)
	if err != nil {
		return err
	}

	txPacketsGauge, err := meter.Float64ObservableGauge(
		"deco_wan_tx_packets",
		metric.WithDescription("Total packets sent on Deco BE63 WAN"),
	)
	if err != nil {
		return err
	}

	scrapeSuccessGauge, err := meter.Float64ObservableGauge(
		"deco_scrape_success",
		metric.WithDescription("Whether the scrape of Deco BE63 was successful (1 = yes, 0 = no)"),
	)
	if err != nil {
		return err
	}

	externalIPInfoGauge, err := meter.Float64ObservableGauge(
		"deco_wan_external_ip_info",
		metric.WithDescription("External WAN IP address reported by Deco BE63 UPnP IGD (value is always 1)"),
	)
	if err != nil {
		return err
	}

	natEnabledGauge, err := meter.Float64ObservableGauge(
		"deco_wan_nat_enabled",
		metric.WithDescription("Whether NAT is enabled on Deco BE63 (1 = enabled, 0 = disabled)"),
	)
	if err != nil {
		return err
	}

	connErrorGauge, err := meter.Float64ObservableGauge(
		"deco_wan_has_error",
		metric.WithDescription("Whether Deco BE63 reports a WAN connection error (1 = error, 0 = ERROR_NONE)"),
	)
	if err != nil {
		return err
	}

	portMappingsGauge, err := meter.Float64ObservableGauge(
		"deco_upnp_port_mappings",
		metric.WithDescription("Number of active UPnP port forwarding mappings on Deco BE63"),
	)
	if err != nil {
		return err
	}

	// Legacy aliases to preserve backward compatibility for existing dashboards/alerts
	legacyUptimeGauge, _ := meter.Float64ObservableGauge("google_wifi_uptime_seconds")
	legacyOnlineGauge, _ := meter.Float64ObservableGauge("google_wifi_wan_online")
	legacyWanLinkGauge, _ := meter.Float64ObservableGauge("google_wifi_wan_link")
	legacyScrapeSuccessGauge, _ := meter.Float64ObservableGauge("google_wifi_scrape_success")

	collector := NewDecoCollector(descURL)

	instruments := []metric.Observable{
		uptimeGauge,
		onlineGauge,
		wanLinkGauge,
		rxBytesGauge,
		txBytesGauge,
		rxPacketsGauge,
		txPacketsGauge,
		scrapeSuccessGauge,
		externalIPInfoGauge,
		natEnabledGauge,
		connErrorGauge,
		portMappingsGauge,
	}
	if legacyUptimeGauge != nil {
		instruments = append(instruments, legacyUptimeGauge, legacyOnlineGauge, legacyWanLinkGauge, legacyScrapeSuccessGauge)
	}

	_, err = meter.RegisterCallback(func(ctx context.Context, obs metric.Observer) error {
		status, err := collector.Scrape(ctx)
		if err != nil {
			log.Printf("Deco BE63 scrape failed: %v", err)
			obs.ObserveFloat64(scrapeSuccessGauge, 0)
			if legacyScrapeSuccessGauge != nil {
				obs.ObserveFloat64(legacyScrapeSuccessGauge, 0)
			}
			return nil
		}

		obs.ObserveFloat64(scrapeSuccessGauge, 1)
		obs.ObserveFloat64(uptimeGauge, status.UptimeSeconds)

		onlineVal := 0.0
		if status.Online {
			onlineVal = 1.0
		}
		obs.ObserveFloat64(onlineGauge, onlineVal)

		linkVal := 0.0
		if status.PhysicalLink {
			linkVal = 1.0
		}
		obs.ObserveFloat64(wanLinkGauge, linkVal)

		obs.ObserveFloat64(rxBytesGauge, status.RxBytes)
		obs.ObserveFloat64(txBytesGauge, status.TxBytes)
		obs.ObserveFloat64(rxPacketsGauge, status.RxPackets)
		obs.ObserveFloat64(txPacketsGauge, status.TxPackets)

		if status.ExternalIP != "" {
			obs.ObserveFloat64(externalIPInfoGauge, 1, metric.WithAttributes(attribute.String("ip", status.ExternalIP)))
		}
		natVal := 0.0
		if status.NATEnabled {
			natVal = 1.0
		}
		obs.ObserveFloat64(natEnabledGauge, natVal)

		errVal := 0.0
		if status.LastConnError != "" && !strings.EqualFold(status.LastConnError, "ERROR_NONE") {
			errVal = 1.0
		}
		obs.ObserveFloat64(connErrorGauge, errVal, metric.WithAttributes(attribute.String("error", status.LastConnError)))
		obs.ObserveFloat64(portMappingsGauge, float64(status.PortMappingCount))

		// Legacy aliases
		if legacyUptimeGauge != nil {
			obs.ObserveFloat64(legacyScrapeSuccessGauge, 1)
			obs.ObserveFloat64(legacyUptimeGauge, status.UptimeSeconds)
			obs.ObserveFloat64(legacyOnlineGauge, onlineVal)
			obs.ObserveFloat64(legacyWanLinkGauge, linkVal)
		}

		return nil
	}, instruments...)

	return err
}
