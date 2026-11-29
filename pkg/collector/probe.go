package collector

import (
	"context"
	"log"
	"math"
	"net"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type ProbeTarget struct {
	Name    string
	Address string
}

type probeResult struct {
	RTTMs     float64
	JitterMs  float64
	LossRatio float64
	Success   float64
	HasRTT    bool
}

// NetworkProbeCollector periodically measures TCP connect RTT, jitter, and burst loss
// against the local AT&T gateway and public internet endpoints so LAN vs WAN stalls are
// immediately distinguishable in Grafana.
type NetworkProbeCollector struct {
	mu      sync.RWMutex
	targets []ProbeTarget
	results map[string]probeResult
	prevRTT map[string]float64
}

func NewNetworkProbeCollector(targets []ProbeTarget) *NetworkProbeCollector {
	return &NetworkProbeCollector{
		targets: targets,
		results: make(map[string]probeResult, len(targets)),
		prevRTT: make(map[string]float64, len(targets)),
	}
}

func (c *NetworkProbeCollector) RunLoop(ctx context.Context, interval time.Duration) {
	log.Printf("Starting network latency/loss probe loop (%d targets, interval=%v)...", len(c.targets), interval)
	c.probeAll(ctx)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.probeAll(ctx)
		}
	}
}

func probeTargetBurst(ctx context.Context, addr string, count int, timeout time.Duration) (avgRTTMs float64, lossRatio float64, ok bool) {
	var sumMs float64
	var successes int
	dialer := net.Dialer{Timeout: timeout}

	for i := 0; i < count; i++ {
		if ctx.Err() != nil {
			break
		}
		start := time.Now()
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		elapsed := float64(time.Since(start).Microseconds()) / 1000.0
		if err == nil {
			_ = conn.Close()
			sumMs += elapsed
			successes++
		}
		if i < count-1 {
			select {
			case <-ctx.Done():
				break
			case <-time.After(150 * time.Millisecond):
			}
		}
	}

	if count == 0 {
		return 0, 1, false
	}
	lossRatio = float64(count-successes) / float64(count)
	if successes == 0 {
		return 0, 1, false
	}
	return sumMs / float64(successes), lossRatio, true
}

func (c *NetworkProbeCollector) probeAll(ctx context.Context) {
	var wg sync.WaitGroup
	for _, tgt := range c.targets {
		t := tgt
		wg.Add(1)
		go func() {
			defer wg.Done()
			avgMs, loss, ok := probeTargetBurst(ctx, t.Address, 4, 2*time.Second)

			c.mu.Lock()
			defer c.mu.Unlock()
			res := probeResult{
				LossRatio: loss,
			}
			if ok {
				res.Success = 1
				res.RTTMs = avgMs
				res.HasRTT = true
				if prev, exists := c.prevRTT[t.Name]; exists {
					res.JitterMs = math.Abs(avgMs - prev)
				}
				c.prevRTT[t.Name] = avgMs
			} else {
				res.Success = 0
			}
			c.results[t.Name] = res
		}()
	}
	wg.Wait()
}

func (c *NetworkProbeCollector) RegisterMetrics(meter metric.Meter) error {
	rttGauge, err := meter.Float64ObservableGauge(
		"network_probe_rtt_ms",
		metric.WithDescription("Average TCP connect round-trip latency in milliseconds"),
	)
	if err != nil {
		return err
	}
	jitterGauge, err := meter.Float64ObservableGauge(
		"network_probe_jitter_ms",
		metric.WithDescription("Absolute RTT delta between consecutive probe cycles in milliseconds"),
	)
	if err != nil {
		return err
	}
	lossGauge, err := meter.Float64ObservableGauge(
		"network_probe_loss_ratio",
		metric.WithDescription("Fraction of failed TCP probes in the latest burst (0.0 to 1.0)"),
	)
	if err != nil {
		return err
	}
	successGauge, err := meter.Float64ObservableGauge(
		"network_probe_success",
		metric.WithDescription("Whether at least one probe succeeded in the latest burst (1 = up, 0 = down)"),
	)
	if err != nil {
		return err
	}

	_, err = meter.RegisterCallback(func(ctx context.Context, obs metric.Observer) error {
		c.mu.RLock()
		defer c.mu.RUnlock()

		for _, t := range c.targets {
			res, ok := c.results[t.Name]
			if !ok {
				continue
			}
			attrs := metric.WithAttributes(
				attribute.String("target", t.Name),
				attribute.String("address", t.Address),
			)
			obs.ObserveFloat64(successGauge, res.Success, attrs)
			obs.ObserveFloat64(lossGauge, res.LossRatio, attrs)
			if res.HasRTT {
				obs.ObserveFloat64(rttGauge, res.RTTMs, attrs)
				obs.ObserveFloat64(jitterGauge, res.JitterMs, attrs)
			}
		}
		return nil
	}, rttGauge, jitterGauge, lossGauge, successGauge)

	return err
}
