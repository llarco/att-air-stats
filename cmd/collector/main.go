package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/llarco/att-air-stats/pkg/collector"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

func getEnv(key, defaultVal string) string {
	if val, ok := os.LookupEnv(key); ok {
		return val
	}
	return defaultVal
}

func initMeterProvider(ctx context.Context, collectorAddr string, exportInterval time.Duration) (*sdkmetric.MeterProvider, error) {
	log.Printf("Connecting to OpenTelemetry Collector at %s...", collectorAddr)
	
	exporter, err := otlpmetricgrpc.New(ctx,
		otlpmetricgrpc.WithInsecure(),
		otlpmetricgrpc.WithEndpoint(collectorAddr),
	)
	if err != nil {
		return nil, err
	}

	res, err := resource.New(ctx,
		resource.WithAttributes(
			attribute.String("service.name", "internet-monitor"),
		),
	)
	if err != nil {
		return nil, err
	}

	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter, sdkmetric.WithInterval(exportInterval))),
		sdkmetric.WithResource(res),
	)
	
	otel.SetMeterProvider(mp)
	return mp, nil
}

func main() {
	log.Println("Starting Internet Connectivity Monitor backend (OpenTelemetry version)...")

	port := getEnv("PORT", "8080")
	decoDescURL := getEnv("DECO_DESC_URL", "http://192.168.68.1:1900/nkizz/rootDesc.xml")
	decoWebURL := getEnv("DECO_WEB_URL", "http://192.168.68.1")
	decoPassPath := getEnv("DECO_PASS_PATH", "/Users/luislarco/deco.pass")
	attModemURL := getEnv("ATT_MODEM_URL", "http://192.168.1.254")
	attPassPath := getEnv("ATT_PASS_PATH", "/Users/luislarco/att-router.pass")
	otelCollectorAddr := getEnv("OTEL_COLLECTOR_ADDR", "otel-collector:4317")

	speedtestIntervalStr := getEnv("SPEEDTEST_INTERVAL", "5m")
	speedtestInterval, err := time.ParseDuration(speedtestIntervalStr)
	if err != nil {
		log.Fatalf("Invalid SPEEDTEST_INTERVAL '%s': %v", speedtestIntervalStr, err)
	}

	speedtestHostURL := getEnv("SPEEDTEST_HOST_URL", "")
	speedtestInitialDelayStr := getEnv("SPEEDTEST_INITIAL_DELAY", "30s")
	speedtestInitialDelay, err := time.ParseDuration(speedtestInitialDelayStr)
	if err != nil {
		log.Fatalf("Invalid SPEEDTEST_INITIAL_DELAY '%s': %v", speedtestInitialDelayStr, err)
	}

	cellularIntervalStr := getEnv("CELLULAR_INTERVAL", "10s")
	cellularInterval, err := time.ParseDuration(cellularIntervalStr)
	if err != nil {
		log.Fatalf("Invalid CELLULAR_INTERVAL '%s': %v", cellularIntervalStr, err)
	}

	decoWebIntervalStr := getEnv("DECO_WEB_INTERVAL", "30s")
	decoWebInterval, err := time.ParseDuration(decoWebIntervalStr)
	if err != nil {
		log.Fatalf("Invalid DECO_WEB_INTERVAL '%s': %v", decoWebIntervalStr, err)
	}

	exportIntervalStr := getEnv("EXPORT_INTERVAL", "10s")
	exportInterval, err := time.ParseDuration(exportIntervalStr)
	if err != nil {
		log.Fatalf("Invalid EXPORT_INTERVAL '%s': %v", exportIntervalStr, err)
	}

	log.Printf("Deco BE63 RootDesc URL: %s", decoDescURL)
	log.Printf("Deco BE63 Web API URL: %s (pass=%s, interval=%v)", decoWebURL, decoPassPath, decoWebInterval)
	log.Printf("AT&T Modem URL: %s", attModemURL)
	log.Printf("AT&T Password Path: %s", attPassPath)
	log.Printf("Speedtest Interval: %v", speedtestInterval)
	log.Printf("Cellular Scrape Interval: %v", cellularInterval)
	log.Printf("Metrics Push Interval: %v", exportInterval)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Initialize OpenTelemetry Provider
	mp, err := initMeterProvider(ctx, otelCollectorAddr, exportInterval)
	if err != nil {
		log.Fatalf("Failed to initialize MeterProvider: %v", err)
	}
	defer func() {
		if err := mp.Shutdown(ctx); err != nil {
			log.Printf("Failed to shutdown MeterProvider: %v", err)
		}
	}()

	meter := otel.Meter("internet-monitor")

	// 1. Register Deco BE63 UPnP & Web API metrics
	if err := collector.RegisterDecoMetrics(meter, decoDescURL); err != nil {
		log.Fatalf("Failed to register Deco BE63 UPnP metrics: %v", err)
	}
	decoWebCollector := collector.NewDecoWebCollector(decoWebURL, decoPassPath)
	if err := decoWebCollector.RegisterMetrics(meter); err != nil {
		log.Fatalf("Failed to register Deco BE63 Web API metrics: %v", err)
	}
	go decoWebCollector.RunLoop(ctx, decoWebInterval)

	// 2. Register Speedtest metrics (runs on background loop + OTel callbacks)
	stCollector := collector.NewSpeedtestCollector(speedtestHostURL, speedtestInitialDelay)
	if err := stCollector.RegisterMetrics(meter); err != nil {
		log.Fatalf("Failed to register Speedtest metrics: %v", err)
	}
	go stCollector.RunLoop(ctx, speedtestInterval)

	// 3. Register AT&T Air metrics (broadband on OTel callback, cellular on background loop)
	attCollector := collector.NewAttAirCollector(attModemURL, attPassPath)
	if err := attCollector.RegisterMetrics(meter); err != nil {
		log.Fatalf("Failed to register AT&T Air metrics: %v", err)
	}
	go attCollector.RunCellularLoop(ctx, cellularInterval)

	// 4. Register active network latency, jitter, and packet-loss probes
	probeCollector := collector.NewNetworkProbeCollector([]collector.ProbeTarget{
		{Name: "att_gateway", Address: "192.168.1.254:80"},
		{Name: "cloudflare_dns", Address: "1.1.1.1:443"},
		{Name: "google_dns", Address: "8.8.8.8:443"},
	})
	if err := probeCollector.RegisterMetrics(meter); err != nil {
		log.Fatalf("Failed to register Network Probe metrics: %v", err)
	}
	go probeCollector.RunLoop(ctx, 15*time.Second)

	// HTTP server for healthchecks, process metrics, and east-west control APIs
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})
	mux.HandleFunc("/metrics", serveProcessMetrics)
	mux.HandleFunc("/api/v1/speedtest/trigger", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		log.Println("Received east-west TriggerSpeedtest request")
		res, err := stCollector.TriggerNow(r.Context())
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":  err.Error(),
				"result": res,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	})

	server := &http.Server{
		Addr:    ":" + port,
		Handler: mux,
	}

	go func() {
		log.Printf("Health check server listening on port %s...", port)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server failed: %v", err)
		}
	}()

	// Graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan

	log.Println("Shutting down backend...")
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Fatalf("Server shutdown failed: %v", err)
	}

	log.Println("Backend stopped cleanly.")
}

func serveProcessMetrics(w http.ResponseWriter, _ *http.Request) {
	var rssBytes float64
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) >= 2 {
			if pages, err := strconv.ParseFloat(fields[1], 64); err == nil {
				rssBytes = pages * float64(os.Getpagesize())
			}
		}
	}
	if rssBytes == 0 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		rssBytes = float64(ms.Sys)
	}

	var cpuSeconds float64
	if raw, err := os.ReadFile("/proc/self/stat"); err == nil {
		s := string(raw)
		if idx := strings.LastIndex(s, ")"); idx != -1 && idx+2 < len(s) {
			fields := strings.Fields(s[idx+2:])
			// utime is field 14 overall (index 11 after ')'), stime is field 15 (index 12)
			if len(fields) > 12 {
				utime, _ := strconv.ParseFloat(fields[11], 64)
				stime, _ := strconv.ParseFloat(fields[12], 64)
				cpuSeconds = (utime + stime) / 100.0
			}
		}
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# HELP process_resident_memory_bytes Resident memory size in bytes.\n")
	fmt.Fprintf(w, "# TYPE process_resident_memory_bytes gauge\n")
	fmt.Fprintf(w, "process_resident_memory_bytes %.0f\n", rssBytes)
	fmt.Fprintf(w, "# HELP process_cpu_seconds_total Total user and system CPU time spent in seconds.\n")
	fmt.Fprintf(w, "# TYPE process_cpu_seconds_total counter\n")
	fmt.Fprintf(w, "process_cpu_seconds_total %.6f\n", cpuSeconds)
	fmt.Fprintf(w, "# HELP go_goroutines Number of goroutines that currently exist.\n")
	fmt.Fprintf(w, "# TYPE go_goroutines gauge\n")
	fmt.Fprintf(w, "go_goroutines %d\n", runtime.NumGoroutine())
}
