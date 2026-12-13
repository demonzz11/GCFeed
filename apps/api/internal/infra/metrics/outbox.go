package inframetrics

import "github.com/prometheus/client_golang/prometheus"

var (
	OutboxRows      = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "gcfeed_outbox_rows", Help: "Current unsent deliveries in MySQL."}, []string{"status"})
	OutboxOldest    = prometheus.NewGauge(prometheus.GaugeOpts{Name: "gcfeed_outbox_oldest_pending_seconds", Help: "Age of oldest pending delivery."})
	OutboxPublish   = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "gcfeed_outbox_publish_total", Help: "Relay outcomes per destination."}, []string{"target", "result"})
	OutboxRecovered = prometheus.NewCounter(prometheus.CounterOpts{Name: "gcfeed_outbox_lease_expired_total", Help: "Expired deliveries reclaimed or quarantined."})
)

func init() { prometheus.MustRegister(OutboxRows, OutboxOldest, OutboxPublish, OutboxRecovered) }
