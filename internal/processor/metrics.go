package processor

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/obs"
)

var (
	mRecords = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_processor_records_total", Help: "Records handled, by result."}, []string{"result"})
	mIncidents = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_incidents_total", Help: "Incidents raised, by kind."}, []string{"kind"})
	mBatch = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "fleet_processor_batch_size", Help: "Records per poll.",
		Buckets: prometheus.ExponentialBuckets(1, 4, 8)})
	mFlush = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "fleet_processor_flush_seconds", Help: "Sink flush latency.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 14)}, []string{"sink"})
	mE2E = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "fleet_e2e_latency_seconds", Help: "Kafka produce timestamp to state visible in Redis.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 16)})
	mRetries = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_processor_retries_total", Help: "Sink retries."}, []string{"sink"})
	mLag = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "fleet_consumer_lag_records", Help: "Records behind the high watermark (assigned partitions)."})
	mVehicles = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fleet_vehicles", Help: "Vehicles by status as seen by this instance."}, []string{"status"})
	mRebalances = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_processor_rebalances_total", Help: "Partition assignment changes."}, []string{"event"})
)

func init() {
	obs.Reg.MustRegister(mRecords, mIncidents, mBatch, mFlush, mE2E, mRetries, mLag, mVehicles, mRebalances)
}
