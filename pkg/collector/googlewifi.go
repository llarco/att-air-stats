package collector

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/metric"
)

type GoogleWifiStatus struct {
	System struct {
		Lan0Link bool `json:"lan0Link"`
		Uptime   int  `json:"uptime"`
	} `json:"system"`
	Wan struct {
		EthernetLink bool `json:"ethernetLink"`
		Online       bool `json:"online"`
	} `json:"wan"`
}

func RegisterGoogleWifiMetrics(meter metric.Meter, url string) error {
	uptimeGauge, err := meter.Float64ObservableGauge(
		"google_wifi_uptime_seconds",
		metric.WithDescription("Uptime of the Google Wifi router in seconds"),
	)
	if err != nil {
		return err
	}

	onlineGauge, err := meter.Float64ObservableGauge(
		"google_wifi_wan_online",
		metric.WithDescription("Whether Google Wifi WAN is online (1 = online, 0 = offline)"),
	)
	if err != nil {
		return err
	}

	lanLinkGauge, err := meter.Float64ObservableGauge(
		"google_wifi_lan0_link",
		metric.WithDescription("Whether Google Wifi LAN link is up (1 = up, 0 = down)"),
	)
	if err != nil {
		return err
	}

	wanLinkGauge, err := meter.Float64ObservableGauge(
		"google_wifi_wan_link",
		metric.WithDescription("Whether Google Wifi WAN physical link is up (1 = up, 0 = down)"),
	)
	if err != nil {
		return err
	}

	scrapeSuccessGauge, err := meter.Float64ObservableGauge(
		"google_wifi_scrape_success",
		metric.WithDescription("Whether the scrape of Google Wifi was successful (1 = yes, 0 = no)"),
	)
	if err != nil {
		return err
	}

	client := &http.Client{
		Timeout: 4 * time.Second,
	}

	_, err = meter.RegisterCallback(func(ctx context.Context, obs metric.Observer) error {
		resp, err := client.Get(url + "/api/v1/status")
		if err != nil {
			log.Printf("Google Wifi scrape failed: %v", err)
			obs.ObserveFloat64(scrapeSuccessGauge, 0)
			return nil
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			log.Printf("Google Wifi returned HTTP status %d", resp.StatusCode)
			obs.ObserveFloat64(scrapeSuccessGauge, 0)
			return nil
		}

		var status GoogleWifiStatus
		if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
			log.Printf("Failed to decode Google Wifi response: %v", err)
			obs.ObserveFloat64(scrapeSuccessGauge, 0)
			return nil
		}

		obs.ObserveFloat64(scrapeSuccessGauge, 1)
		obs.ObserveFloat64(uptimeGauge, float64(status.System.Uptime))

		onlineVal := 0.0
		if status.Wan.Online {
			onlineVal = 1.0
		}
		obs.ObserveFloat64(onlineGauge, onlineVal)

		lanVal := 0.0
		if status.System.Lan0Link {
			lanVal = 1.0
		}
		obs.ObserveFloat64(lanLinkGauge, lanVal)

		wanVal := 0.0
		if status.Wan.EthernetLink {
			wanVal = 1.0
		}
		obs.ObserveFloat64(wanLinkGauge, wanVal)

		return nil
	}, uptimeGauge, onlineGauge, lanLinkGauge, wanLinkGauge, scrapeSuccessGauge)

	return err
}
