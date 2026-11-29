package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/showwin/speedtest-go/speedtest"
	"go.opentelemetry.io/otel/metric"
)

type SpeedtestCollector struct {
	mu           sync.RWMutex
	runMu        sync.Mutex
	inFlight     bool
	hostURL      string
	initialDelay time.Duration
	client       *http.Client

	dlSpeed      float64
	ulSpeed      float64
	latency      float64
	pingJitterMs float64
	dlLatencyMs  float64
	ulLatencyMs  float64
	lastRun      time.Time
	runSuccess   float64
	hasResult    bool
}

type SpeedtestResult struct {
	DownloadMbps      float64 `json:"download_mbps"`
	UploadMbps        float64 `json:"upload_mbps"`
	PingMs            float64 `json:"ping_ms"`
	PingJitterMs      float64 `json:"ping_jitter_ms"`
	DownloadLatencyMs float64 `json:"download_latency_ms"`
	UploadLatencyMs   float64 `json:"upload_latency_ms"`
	LastRunUnix       int64   `json:"last_run_unix"`
	OK                bool    `json:"ok"`
	AlreadyRunning    bool    `json:"already_running"`
}

type hostSpeedtestResponse struct {
	DownloadMbps      float64 `json:"download_mbps"`
	UploadMbps        float64 `json:"upload_mbps"`
	LatencySeconds    float64 `json:"latency_seconds"`
	PingJitterMs      float64 `json:"ping_jitter_ms"`
	DLLatencyMs       float64 `json:"dl_latency_ms"`
	ULLatencyMs       float64 `json:"ul_latency_ms"`
	PacketLossPercent float64 `json:"packet_loss_percent"`
	ISP               string  `json:"isp"`
	ServerName        string  `json:"server_name"`
	ServerLocation    string  `json:"server_location"`
}

func NewSpeedtestCollector(hostURL string, initialDelay time.Duration) *SpeedtestCollector {
	return &SpeedtestCollector{
		hostURL:      hostURL,
		initialDelay: initialDelay,
		client: &http.Client{
			Timeout: 100 * time.Second,
		},
	}
}

func (c *SpeedtestCollector) RunLoop(ctx context.Context, interval time.Duration) {
	if c.initialDelay > 0 {
		log.Printf("Waiting %v before initial Speedtest...", c.initialDelay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.initialDelay):
		}
	}

	log.Println("Starting initial Speedtest...")
	c.runSpeedtest(ctx)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			log.Println("Running scheduled Speedtest...")
			c.runSpeedtest(ctx)
		}
	}
}

func (c *SpeedtestCollector) runViaHost(ctx context.Context) (hostSpeedtestResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.hostURL, nil)
	if err != nil {
		return hostSpeedtestResponse{}, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return hostSpeedtestResponse{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return hostSpeedtestResponse{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return hostSpeedtestResponse{}, fmt.Errorf("host speedtest HTTP %d: %s", resp.StatusCode, string(body))
	}

	var out hostSpeedtestResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return hostSpeedtestResponse{}, fmt.Errorf("failed to decode host speedtest response: %w", err)
	}
	if out.DownloadMbps <= 0 {
		return hostSpeedtestResponse{}, fmt.Errorf("invalid host speedtest download speed: %.2f", out.DownloadMbps)
	}
	return out, nil
}

func (c *SpeedtestCollector) runViaGo() (hostSpeedtestResponse, error) {
	speedtestClient := speedtest.New(speedtest.WithUserConfig(&speedtest.UserConfig{
		MaxConnections: 2,
	}))
	user, err := speedtest.FetchUserInfo()
	if err != nil {
		return hostSpeedtestResponse{}, fmt.Errorf("fetch user info: %w", err)
	}
	log.Printf("Speedtest Client IP: %s, ISP: %s", user.IP, user.Isp)

	servers, err := speedtestClient.FetchServers()
	if err != nil {
		return hostSpeedtestResponse{}, fmt.Errorf("fetch servers: %w", err)
	}
	targets, err := servers.FindServer([]int{})
	if err != nil || len(targets) == 0 {
		return hostSpeedtestResponse{}, fmt.Errorf("find closest server: %v", err)
	}
	server := targets[0]
	log.Printf("Testing speed against: %s (%s)", server.Name, server.Country)

	if err := server.PingTest(func(latency time.Duration) {}); err != nil {
		return hostSpeedtestResponse{}, fmt.Errorf("ping test: %w", err)
	}
	if err := server.DownloadTest(); err != nil {
		return hostSpeedtestResponse{}, fmt.Errorf("download test: %w", err)
	}
	if err := server.UploadTest(); err != nil {
		return hostSpeedtestResponse{}, fmt.Errorf("upload test: %w", err)
	}
	dl := float64(server.DLSpeed.Mbps())
	ul := float64(server.ULSpeed.Mbps())
	if ul < 0 {
		ul = 0
	}
	return hostSpeedtestResponse{
		DownloadMbps:   dl,
		UploadMbps:     ul,
		LatencySeconds: server.Latency.Seconds(),
		ServerName:     server.Name,
		ServerLocation: server.Country,
	}, nil
}

// TriggerNow runs a speedtest on demand (east-west API from web-monitor).
// If one is already running, it immediately returns AlreadyRunning=true with the latest snapshot.
func (c *SpeedtestCollector) TriggerNow(ctx context.Context) (SpeedtestResult, error) {
	if !c.runMu.TryLock() {
		res := c.Snapshot()
		res.AlreadyRunning = true
		return res, nil
	}
	defer c.runMu.Unlock()

	err := c.executeSpeedtestLocked(ctx)
	return c.Snapshot(), err
}

func (c *SpeedtestCollector) Snapshot() SpeedtestResult {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var lastUnix int64
	if !c.lastRun.IsZero() {
		lastUnix = c.lastRun.Unix()
	}
	return SpeedtestResult{
		DownloadMbps:      c.dlSpeed,
		UploadMbps:        c.ulSpeed,
		PingMs:            c.latency * 1000.0,
		PingJitterMs:      c.pingJitterMs,
		DownloadLatencyMs: c.dlLatencyMs,
		UploadLatencyMs:   c.ulLatencyMs,
		LastRunUnix:       lastUnix,
		OK:                c.runSuccess == 1.0,
	}
}

func (c *SpeedtestCollector) runSpeedtest(ctx context.Context) {
	if !c.runMu.TryLock() {
		log.Println("Skipping scheduled Speedtest: a speedtest is already in progress")
		return
	}
	defer c.runMu.Unlock()
	_ = c.executeSpeedtestLocked(ctx)
}

func (c *SpeedtestCollector) executeSpeedtestLocked(ctx context.Context) error {
	var (
		res hostSpeedtestResponse
		err error
	)
	if c.hostURL != "" {
		res, err = c.runViaHost(ctx)
	} else {
		res, err = c.runViaGo()
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if err != nil {
		log.Printf("Speedtest failed: %v", err)
		c.runSuccess = 0.0
		return err
	}

	c.dlSpeed = res.DownloadMbps
	c.ulSpeed = res.UploadMbps
	c.latency = res.LatencySeconds
	c.pingJitterMs = res.PingJitterMs
	c.dlLatencyMs = res.DLLatencyMs
	c.ulLatencyMs = res.ULLatencyMs
	c.lastRun = time.Now()
	c.runSuccess = 1.0
	c.hasResult = true

	log.Printf("Speedtest completed (%s, %s): DL=%.2f Mbps, UL=%.2f Mbps, Ping=%.2f ms (DL loaded=%.1f ms, UL loaded=%.1f ms)",
		res.ServerName, res.ServerLocation, res.DownloadMbps, res.UploadMbps,
		res.LatencySeconds*1000, res.DLLatencyMs, res.ULLatencyMs)
	return nil
}

func (c *SpeedtestCollector) RegisterMetrics(meter metric.Meter) error {
	runSuccessGauge, err := meter.Float64ObservableGauge(
		"speedtest_run_success",
		metric.WithDescription("Whether the last speedtest run was successful (1 = yes, 0 = no)"),
	)
	if err != nil {
		return err
	}
	dlSpeedGauge, err := meter.Float64ObservableGauge(
		"speedtest_download_mbps",
		metric.WithDescription("Latest internet download speed in Mbps"),
	)
	if err != nil {
		return err
	}
	ulSpeedGauge, err := meter.Float64ObservableGauge(
		"speedtest_upload_mbps",
		metric.WithDescription("Latest internet upload speed in Mbps"),
	)
	if err != nil {
		return err
	}
	latencyGauge, err := meter.Float64ObservableGauge(
		"speedtest_latency_seconds",
		metric.WithDescription("Latest idle ping latency to speedtest server in seconds"),
	)
	if err != nil {
		return err
	}
	pingJitterGauge, err := meter.Float64ObservableGauge(
		"speedtest_ping_jitter_ms",
		metric.WithDescription("Idle ping jitter reported by Ookla speedtest in milliseconds"),
	)
	if err != nil {
		return err
	}
	dlLatencyGauge, err := meter.Float64ObservableGauge(
		"speedtest_download_latency_ms",
		metric.WithDescription("Loaded download latency IQM (bufferbloat indicator) in milliseconds"),
	)
	if err != nil {
		return err
	}
	ulLatencyGauge, err := meter.Float64ObservableGauge(
		"speedtest_upload_latency_ms",
		metric.WithDescription("Loaded upload latency IQM (bufferbloat indicator) in milliseconds"),
	)
	if err != nil {
		return err
	}
	lastRunGauge, err := meter.Float64ObservableGauge(
		"speedtest_last_run_timestamp_seconds",
		metric.WithDescription("Epoch timestamp of the last successful speedtest run"),
	)
	if err != nil {
		return err
	}

	_, err = meter.RegisterCallback(func(_ context.Context, obs metric.Observer) error {
		c.mu.RLock()
		defer c.mu.RUnlock()

		obs.ObserveFloat64(runSuccessGauge, c.runSuccess)
		if c.hasResult {
			obs.ObserveFloat64(dlSpeedGauge, c.dlSpeed)
			obs.ObserveFloat64(ulSpeedGauge, c.ulSpeed)
			obs.ObserveFloat64(latencyGauge, c.latency)
			obs.ObserveFloat64(pingJitterGauge, c.pingJitterMs)
			obs.ObserveFloat64(dlLatencyGauge, c.dlLatencyMs)
			obs.ObserveFloat64(ulLatencyGauge, c.ulLatencyMs)
			obs.ObserveFloat64(lastRunGauge, float64(c.lastRun.Unix()))
		}
		return nil
	}, runSuccessGauge, dlSpeedGauge, ulSpeedGauge, latencyGauge, pingJitterGauge, dlLatencyGauge, ulLatencyGauge, lastRunGauge)

	return err
}
