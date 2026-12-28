package obs

import (
	"crypto/subtle"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	// PrometheusContentType is the Prometheus 0.0.4 text exposition media type (NFR-OBS-2).
	PrometheusContentType = "text/plain; version=0.0.4; charset=utf-8"
)

// MetricFamilySpec documents one metric family and its allowlisted label names.
// No label may ever contain principal_id, account_id, op_id, handle, or token.
type MetricFamilySpec struct {
	Name   string
	Type   string // "counter" | "gauge" | "histogram"
	Help   string
	Labels []string
}

var metricFamilySpecs = []MetricFamilySpec{
	{
		Name:   "tim_auth_events_total",
		Type:   "counter",
		Help:   "Total authentication and authorization events.",
		Labels: []string{"event", "result"},
	},
	{
		Name:   "tim_gate_decisions_total",
		Type:   "counter",
		Help:   "Total confirmation gate decisions by channel and outcome.",
		Labels: []string{"channel", "decision"},
	},
	{
		Name:   "tim_http_requests_total",
		Type:   "counter",
		Help:   "Total HTTP requests handled by route template and status code.",
		Labels: []string{"route", "code"},
	},
	{
		Name:   "tim_mcp_tool_calls_total",
		Type:   "counter",
		Help:   "Total MCP tool invocations by tool name and outcome.",
		Labels: []string{"tool", "outcome"},
	},
	{
		Name:   "tim_mcp_tool_duration_seconds",
		Type:   "histogram",
		Help:   "Latency distribution of MCP tool invocations in seconds.",
		Labels: []string{"tool"},
	},
	{
		Name:   "tim_operations_total",
		Type:   "counter",
		Help:   "Total operation phase transitions by operation kind and phase.",
		Labels: []string{"kind", "phase"},
	},
	{
		Name:   "tim_quota_remaining",
		Type:   "gauge",
		Help:   "Remaining publishing quota aggregated across accounts by platform and bucket.",
		Labels: []string{"platform", "bucket"},
	},
	{
		Name:   "tim_reconcile_runs_total",
		Type:   "counter",
		Help:   "Total reconciliation runs by outcome.",
		Labels: []string{"result"},
	},
	{
		Name:   "tim_webhook_deliveries_total",
		Type:   "counter",
		Help:   "Total webhook deliveries processed by platform and outcome.",
		Labels: []string{"platform", "result"},
	},
}

var defaultDurationBuckets = []float64{
	0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10,
}

// MetricFamilySpecs returns a copy of all registered metric family specifications
// sorted by metric name.
func MetricFamilySpecs() []MetricFamilySpec {
	out := make([]MetricFamilySpec, len(metricFamilySpecs))
	for i, s := range metricFamilySpecs {
		cp := s
		cp.Labels = append([]string(nil), s.Labels...)
		out[i] = cp
	}
	return out
}

// Metrics is the observability sink interface consumed by internal packages (STORY-11-10).
// Every implementation is safe for concurrent use and emits only low-cardinality,
// non-sensitive labels.
type Metrics interface {
	OperationPhase(kind, phase string)
	GateDecision(channel, decision string)
	QuotaRemaining(platform, bucket string, v float64)
	ReconcileRun(result string)
	WebhookDelivery(platform, result string)
	HTTPRequest(route string, code int)
	ToolCall(tool, outcome string, durationSeconds float64)
	AuthEvent(event, result string)
	Handler() http.Handler
}

type histogramSeries struct {
	buckets []uint64 // aligned with defaultDurationBuckets
	count   uint64
	sum     float64
}

type promRegistry struct {
	mu       sync.RWMutex
	counters map[string]map[string]uint64
	gauges   map[string]map[string]float64
	hists    map[string]map[string]*histogramSeries
}

// NewPrometheus returns a pure-stdlib Prometheus text-exposition Metrics sink and
// its HTTP scrape handler serving text/plain; version=0.0.4 (STORY-11-10 / NFR-OBS-2).
func NewPrometheus() (Metrics, http.Handler) {
	p := &promRegistry{
		counters: make(map[string]map[string]uint64),
		gauges:   make(map[string]map[string]float64),
		hists:    make(map[string]map[string]*histogramSeries),
	}
	for _, spec := range metricFamilySpecs {
		switch spec.Type {
		case "counter":
			p.counters[spec.Name] = make(map[string]uint64)
		case "gauge":
			p.gauges[spec.Name] = make(map[string]float64)
		case "histogram":
			p.hists[spec.Name] = make(map[string]*histogramSeries)
		}
	}
	return p, p.Handler()
}

func (p *promRegistry) incCounter(name string, labels ...string) {
	key := formatLabels(labels...)
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.counters[name]
	if m == nil {
		m = make(map[string]uint64)
		p.counters[name] = m
	}
	m[key]++
}

func (p *promRegistry) setGauge(name string, val float64, labels ...string) {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return
	}
	key := formatLabels(labels...)
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.gauges[name]
	if m == nil {
		m = make(map[string]float64)
		p.gauges[name] = m
	}
	m[key] = val
}

func (p *promRegistry) observeHist(name string, val float64, labels ...string) {
	if math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return
	}
	key := formatLabels(labels...)
	p.mu.Lock()
	defer p.mu.Unlock()
	m := p.hists[name]
	if m == nil {
		m = make(map[string]*histogramSeries)
		p.hists[name] = m
	}
	s := m[key]
	if s == nil {
		s = &histogramSeries{buckets: make([]uint64, len(defaultDurationBuckets))}
		m[key] = s
	}
	for i, bound := range defaultDurationBuckets {
		if val <= bound {
			s.buckets[i]++
		}
	}
	s.count++
	s.sum += val
}

func (p *promRegistry) OperationPhase(kind, phase string) {
	p.incCounter("tim_operations_total", "kind", kind, "phase", phase)
}

func (p *promRegistry) GateDecision(channel, decision string) {
	p.incCounter("tim_gate_decisions_total", "channel", channel, "decision", decision)
}

func (p *promRegistry) QuotaRemaining(platform, bucket string, v float64) {
	p.setGauge("tim_quota_remaining", v, "platform", platform, "bucket", bucket)
}

func (p *promRegistry) ReconcileRun(result string) {
	p.incCounter("tim_reconcile_runs_total", "result", result)
}

func (p *promRegistry) WebhookDelivery(platform, result string) {
	p.incCounter("tim_webhook_deliveries_total", "platform", platform, "result", result)
}

func (p *promRegistry) HTTPRequest(route string, code int) {
	p.incCounter("tim_http_requests_total", "route", route, "code", strconv.Itoa(code))
}

func (p *promRegistry) ToolCall(tool, outcome string, durationSeconds float64) {
	p.incCounter("tim_mcp_tool_calls_total", "tool", tool, "outcome", outcome)
	p.observeHist("tim_mcp_tool_duration_seconds", durationSeconds, "tool", tool)
}

func (p *promRegistry) AuthEvent(event, result string) {
	p.incCounter("tim_auth_events_total", "event", event, "result", result)
}

// Handler returns an http.Handler serving the Prometheus 0.0.4 text exposition format.
func (p *promRegistry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body := p.render()
		w.Header().Set("Content-Type", PrometheusContentType)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(body))
		}
	})
}

func (p *promRegistry) render() string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	var b strings.Builder
	for _, spec := range metricFamilySpecs {
		fmt.Fprintf(&b, "# HELP %s %s\n", spec.Name, spec.Help)
		fmt.Fprintf(&b, "# TYPE %s %s\n", spec.Name, spec.Type)

		switch spec.Type {
		case "counter":
			series := p.counters[spec.Name]
			keys := sortedKeysUint64(series)
			for _, k := range keys {
				fmt.Fprintf(&b, "%s%s %d\n", spec.Name, k, series[k])
			}
		case "gauge":
			series := p.gauges[spec.Name]
			keys := sortedKeysFloat64(series)
			for _, k := range keys {
				fmt.Fprintf(&b, "%s%s %s\n", spec.Name, k, formatFloat(series[k]))
			}
		case "histogram":
			series := p.hists[spec.Name]
			keys := sortedKeysHist(series)
			for _, k := range keys {
				hs := series[k]
				inner := strings.TrimSuffix(strings.TrimPrefix(k, "{"), "}")
				for i, bound := range defaultDurationBuckets {
					lbl := formatBucketLabel(inner, formatFloat(bound))
					fmt.Fprintf(&b, "%s_bucket%s %d\n", spec.Name, lbl, hs.buckets[i])
				}
				fmt.Fprintf(&b, "%s_bucket%s %d\n", spec.Name, formatBucketLabel(inner, "+Inf"), hs.count)
				fmt.Fprintf(&b, "%s_sum%s %s\n", spec.Name, k, formatFloat(hs.sum))
				fmt.Fprintf(&b, "%s_count%s %d\n", spec.Name, k, hs.count)
			}
		}
	}
	return b.String()
}

type nopMetrics struct{}

// NopMetrics returns a no-op Metrics implementation safe to pass when metrics are disabled.
func NopMetrics() Metrics { return nopMetrics{} }

func (nopMetrics) OperationPhase(string, string)              {}
func (nopMetrics) GateDecision(string, string)                {}
func (nopMetrics) QuotaRemaining(string, string, float64)     {}
func (nopMetrics) ReconcileRun(string)                        {}
func (nopMetrics) WebhookDelivery(string, string)             {}
func (nopMetrics) HTTPRequest(string, int)                    {}
func (nopMetrics) ToolCall(string, string, float64)           {}
func (nopMetrics) AuthEvent(string, string)                   {}
func (nopMetrics) Handler() http.Handler                      { return http.NotFoundHandler() }

// MetricsHandler gates /metrics to remote mode with a non-empty bearer token (STORY-11-10 AC3).
//   - If mode != "remote" or metricsToken is empty, returns 404 Not Found.
//   - If Authorization: Bearer <token> is missing or does not match metricsToken (constant-time),
//     returns 401 Unauthorized.
//   - Otherwise delegates to next.
func MetricsHandler(mode, metricsToken string, next http.Handler) http.Handler {
	tokenBytes := []byte(strings.TrimSpace(metricsToken))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode != "remote" || len(tokenBytes) == 0 || next == nil {
			http.NotFound(w, r)
			return
		}
		presented, ok := parseBearerHeader(r.Header.Get("Authorization"))
		if !ok || subtle.ConstantTimeCompare([]byte(presented), tokenBytes) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func parseBearerHeader(header string) (string, bool) {
	if header == "" {
		return "", false
	}
	scheme, rest, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(rest)
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", false
	}
	return tok, true
}

func formatLabels(kv ...string) string {
	if len(kv) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i+1 < len(kv); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(kv[i])
		b.WriteString(`="`)
		b.WriteString(escapeLabelValue(kv[i+1]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func formatBucketLabel(existingInner, le string) string {
	if existingInner == "" {
		return `{le="` + le + `"}`
	}
	return `{` + existingInner + `,le="` + le + `"}`
}

func escapeLabelValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func sortedKeysUint64(m map[string]uint64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeysFloat64(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeysHist(m map[string]*histogramSeries) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
