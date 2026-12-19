// Package metrics defines the Prometheus metrics the agent exposes on /metrics. Deliberately
// scoped to raw byte counts only — no cost math here (see internal/pricing / cmd/collector).
package metrics

import "github.com/prometheus/client_golang/prometheus"

// CrossAZBytesTotal counts bytes transferred, labeled by source/destination AZ and the
// source/destination namespace/workload responsible. It's a Counter (monotonically increasing)
// because conntrack byte counters are cumulative per-connection; the collector computes rates
// via Prometheus `rate()`/`increase()` rather than the agent trying to compute deltas itself.
//
// Destination labels (dst_namespace/dst_workload) enable a workload-to-workload flow view, not
// just zone-to-zone. This does multiply the metric's cardinality by however many distinct
// destination workloads exist — acceptable here since Kubernetes clusters have a bounded,
// modest number of workloads (tens to low hundreds), unlike per-pod or per-connection labels
// which would be unbounded.
var CrossAZBytesTotal = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Namespace: "zonetax",
		Subsystem: "agent",
		Name:      "cross_az_bytes_total",
		Help:      "Cumulative bytes transferred between availability zones, by source/destination zone and source/destination namespace/workload.",
	},
	[]string{"src_zone", "dst_zone", "src_namespace", "src_workload", "dst_namespace", "dst_workload"},
)

// SameAZBytesTotal is the same breakdown for same-zone (non-billable) traffic, kept separate so
// dashboards can show cross-AZ traffic as a fraction of total traffic.
var SameAZBytesTotal = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Namespace: "zonetax",
		Subsystem: "agent",
		Name:      "same_az_bytes_total",
		Help:      "Cumulative bytes transferred within the same availability zone, by zone and originating namespace/workload.",
	},
	[]string{"zone", "src_namespace", "src_workload"},
)

// SampleDurationSeconds observes how long each conntrack sample-and-aggregate cycle takes, to
// catch performance regressions (e.g. huge conntrack tables on busy nodes).
var SampleDurationSeconds = prometheus.NewHistogram(
	prometheus.HistogramOpts{
		Namespace: "zonetax",
		Subsystem: "agent",
		Name:      "sample_duration_seconds",
		Help:      "Time taken to read, parse, and aggregate one conntrack sample.",
		Buckets:   prometheus.DefBuckets,
	},
)

// UnresolvedFlowsTotal counts flows skipped because one or both endpoints couldn't be resolved
// to a known pod/AZ (e.g. traffic to/from outside the cluster). High values are expected on
// nodes handling lots of egress traffic; a sudden change signals a podindex sync problem.
var UnresolvedFlowsTotal = prometheus.NewCounter(
	prometheus.CounterOpts{
		Namespace: "zonetax",
		Subsystem: "agent",
		Name:      "unresolved_flows_total",
		Help:      "Count of conntrack flows skipped because source and/or destination IP could not be resolved to a known pod.",
	},
)

// UnattributedBytesTotal counts bytes on flows ZoneTax could not attribute to two known pods:
// traffic to or from outside the cluster (internet, RDS, S3, load balancers, kubelet) and pods
// not yet in the index. These bytes may still appear on the AWS bill, so exposing them lets an
// operator see how much of their cross-AZ spend ZoneTax cannot explain, instead of silently
// under-reporting.
var UnattributedBytesTotal = prometheus.NewCounter(
	prometheus.CounterOpts{
		Namespace: "zonetax",
		Subsystem: "agent",
		Name:      "unattributed_bytes_total",
		Help:      "Bytes on flows skipped because an endpoint could not be resolved to a known pod (outside-cluster traffic).",
	},
)

// ByteAccountingEnabled is 1 when this node's kernel reports conntrack byte counts, 0 when it
// does not (net.netfilter.nf_conntrack_acct=0, so every flow's bytes are unknown), and -1 until
// the agent has seen a non-empty conntrack table. The collector treats 0 as "cost unknown".
var ByteAccountingEnabled = prometheus.NewGauge(
	prometheus.GaugeOpts{
		Namespace: "zonetax",
		Subsystem: "agent",
		Name:      "byte_accounting_enabled",
		Help:      "1 if kernel conntrack byte accounting is on, 0 if off (fix: sysctl -w net.netfilter.nf_conntrack_acct=1), -1 if not yet determined.",
	},
)

// FlowsWithoutBytesTotal counts flow-samples for pod traffic this agent owns that carry no byte
// counts: a long-lived connection is counted again every sample. A rising rate means some of
// this node's pod traffic is not being measured.
var FlowsWithoutBytesTotal = prometheus.NewCounter(
	prometheus.CounterOpts{
		Namespace: "zonetax",
		Subsystem: "agent",
		Name:      "flows_without_bytes_total",
		Help:      "Flow-samples (one per flow per sample) with no byte counts because conntrack accounting was off when the flow started.",
	},
)

// MustRegister registers all agent metrics with the given registerer. Called once at startup;
// panics on duplicate registration (a programming error, not a runtime condition to recover from).
func MustRegister(reg prometheus.Registerer) {
	reg.MustRegister(CrossAZBytesTotal, SameAZBytesTotal, SampleDurationSeconds, UnresolvedFlowsTotal, UnattributedBytesTotal,
		ByteAccountingEnabled, FlowsWithoutBytesTotal)
}
