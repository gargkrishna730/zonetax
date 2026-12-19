// Package costengine turns scraped zonetax_agent_cross_az_bytes_total metric families into
// dollar costs, using the pricing table in internal/pricing. It has no knowledge of HTTP,
// Kubernetes, or Prometheus wire formats — those live in internal/scrape and internal/api.
package costengine

import (
	dto "github.com/prometheus/client_model/go"
	"sort"

	"github.com/gargkrishna730/zonetax/internal/pricing"
)

const (
	crossAZMetricName = "zonetax_agent_cross_az_bytes_total"
	sameAZMetricName  = "zonetax_agent_same_az_bytes_total"
	// unattributedMetricName carries bytes on flows with an endpoint outside the cluster. Not
	// billed by ZoneTax (it cannot tell which side crossed an AZ), but reported so the UI can
	// state how much traffic ZoneTax could not explain.
	unattributedMetricName = "zonetax_agent_unattributed_bytes_total"
	bytesPerGB             = 1e9

	// crossAZBillingMultiplier accounts for how AWS actually bills cross-AZ transfer: the
	// pricing table stores AWS's published PER-DIRECTION rate (e.g. $0.01/GB for us-east-1,
	// matching aws.amazon.com/ec2/pricing/on-demand/#Data_Transfer), but a single GB that
	// crosses an AZ boundary is billed TWICE — once as egress from the sender's AZ, once as
	// ingress to the receiver's AZ — for a real total of $0.02/GB. Our agent only observes
	// and reports bytes from the source side of each connection (see internal/aggregator), so
	// without this multiplier we'd silently under-report the real AWS bill by exactly 2x.
	// See: https://www.lastweekinaws.com/blog/aws-cross-az-data-transfer-costs-more-than-aws-says/
	crossAZBillingMultiplier = 2
)

// Entry is one costed cross-AZ traffic bucket: bytes observed between two zones, attributed to
// the source namespace/workload, with the resulting dollar cost applied. DstNamespace/DstWorkload
// identify the destination workload the traffic went to, enabling a workload-to-workload flow
// view in addition to the zone-to-zone one.
type Entry struct {
	SrcZone      string  `json:"src_zone"`
	DstZone      string  `json:"dst_zone"`
	SrcNamespace string  `json:"src_namespace"`
	SrcWorkload  string  `json:"src_workload"`
	DstNamespace string  `json:"dst_namespace"`
	DstWorkload  string  `json:"dst_workload"`
	Bytes        float64 `json:"bytes"`
	GB           float64 `json:"gb"`
	CostUSD      float64 `json:"cost_usd"`
}

// Summary is the full costed picture for one collection cycle: cross-AZ entries plus aggregate
// totals, including how much same-AZ (non-billable) traffic exists for context.
type Summary struct {
	Cloud  string `json:"cloud"`
	Region string `json:"region"`
	// PricePerGBDirection is the raw AWS-published per-direction rate from the pricing table
	// (e.g. $0.01/GB). EffectivePricePerGB is what a GB of *observed* (one-directional) traffic
	// actually costs once billed twice — see crossAZBillingMultiplier — and is what CostUSD on
	// each Entry and TotalCrossAZCost are computed from.
	PricePerGBDirection float64 `json:"price_per_gb_direction_usd"`
	EffectivePricePerGB float64 `json:"effective_price_per_gb_usd"`
	Entries             []Entry `json:"entries"`
	TotalCrossAZGB      float64 `json:"total_cross_az_gb"`
	TotalCrossAZCost    float64 `json:"total_cross_az_cost_usd"`
	TotalSameAZGB       float64 `json:"total_same_az_gb"`
	// TotalUnattributedGB is traffic ZoneTax saw but could not attribute to two in-cluster pods
	// (internet, managed services, load balancers). Some of it may be billed by the cloud; it is
	// reported separately rather than guessed at.
	TotalUnattributedGB float64 `json:"total_unattributed_gb"`
	// Coverage reports how much of the cluster was actually measured this cycle. A node with no
	// running agent contributes no traffic, which would otherwise silently look like zero cost
	// rather than missing data.
	Coverage Coverage `json:"coverage"`
}

// Coverage describes how completely this summary observed the cluster. ZoneTax's contract is
// that missing data is reported as missing, never as $0 and never extrapolated, so the API
// exposes these counts and the UI can warn when a cluster is only partially measured.
type Coverage struct {
	// NodesTotal is how many nodes exist in the cluster.
	NodesTotal int `json:"nodes_total"`
	// AgentsScraped is how many agents returned metrics this cycle.
	AgentsScraped int `json:"agents_scraped"`
	// AgentsFailed is how many discovered agents could not be scraped.
	AgentsFailed int `json:"agents_failed"`
	// UnmeasuredNodes names nodes with no reporting agent (pod Pending, missing, or unscrapable).
	// Traffic sourced from these nodes is NOT in the totals above.
	UnmeasuredNodes []string `json:"unmeasured_nodes,omitempty"`
	// NodesWithoutByteAccounting names nodes whose agent was scraped but reports kernel
	// conntrack byte accounting as off (nf_conntrack_acct=0). Their traffic is unknown, not zero.
	NodesWithoutByteAccounting []string `json:"nodes_without_byte_accounting,omitempty"`
	// AgentsWithoutByteAccounting counts scraped agent pods reporting accounting off. Counted
	// per pod (not node) so Measured() subtracts like from like during a DaemonSet rollout.
	AgentsWithoutByteAccounting int `json:"agents_without_byte_accounting"`
}

// Complete reports whether every node in the cluster was measured this cycle.
func (c Coverage) Complete() bool {
	return c.NodesTotal > 0 && len(c.UnmeasuredNodes) == 0 && c.AgentsFailed == 0 &&
		len(c.NodesWithoutByteAccounting) == 0
}

// Measured is how many agents actually measured bytes: scraped, with byte accounting on.
func (c Coverage) Measured() int {
	return c.AgentsScraped - c.AgentsWithoutByteAccounting
}

// Compute sums the given cross-AZ and same-AZ metric families (typically merged from multiple
// scraped agents — see MergeFamilies) and prices the cross-AZ totals using the pricing table for
// the given cloud/region. Note: these are cumulative counter values since each agent process
// started (Prometheus counter semantics), not a rate — see docs/architecture.md for why the
// agent intentionally exposes raw cumulative counters rather than computing its own deltas.
func Compute(families map[string]*dto.MetricFamily, table *pricing.Table, cloud, region string) (Summary, error) {
	pricePerGBDirection, err := table.CrossAZPerGB(cloud, region)
	if err != nil {
		return Summary{}, err
	}
	effectivePricePerGB := pricePerGBDirection * crossAZBillingMultiplier

	summary := Summary{
		Cloud:               cloud,
		Region:              region,
		PricePerGBDirection: pricePerGBDirection,
		EffectivePricePerGB: effectivePricePerGB,
	}

	if mf, ok := families[crossAZMetricName]; ok {
		for _, m := range mf.GetMetric() {
			labels := labelMap(m.GetLabel())
			bytes := m.GetCounter().GetValue()
			gb := bytes / bytesPerGB
			cost := gb * effectivePricePerGB

			summary.Entries = append(summary.Entries, Entry{
				SrcZone:      labels["src_zone"],
				DstZone:      labels["dst_zone"],
				SrcNamespace: labels["src_namespace"],
				SrcWorkload:  labels["src_workload"],
				DstNamespace: labels["dst_namespace"],
				DstWorkload:  labels["dst_workload"],
				Bytes:        bytes,
				GB:           gb,
				CostUSD:      cost,
			})
			summary.TotalCrossAZGB += gb
			summary.TotalCrossAZCost += cost
		}
	}

	if mf, ok := families[unattributedMetricName]; ok {
		for _, m := range mf.GetMetric() {
			summary.TotalUnattributedGB += m.GetCounter().GetValue() / bytesPerGB
		}
	}

	if mf, ok := families[sameAZMetricName]; ok {
		for _, m := range mf.GetMetric() {
			summary.TotalSameAZGB += m.GetCounter().GetValue() / bytesPerGB
		}
	}

	return summary, nil
}

func labelMap(pairs []*dto.LabelPair) map[string]string {
	m := make(map[string]string, len(pairs))
	for _, p := range pairs {
		m[p.GetName()] = p.GetValue()
	}
	return m
}

// MergeFamilies sums metric values across multiple agents' scraped families, keyed by the full
// label set. Each agent only reports flows where it observed the *source* side of the
// connection (see internal/aggregator), so summing across agents does not double-count a given
// flow — but multiple agents can each contribute distinct label combinations, or (across
// process restarts within one scrape cycle) the same combination, which does need summing.
func MergeFamilies(perAgent []map[string]*dto.MetricFamily) map[string]*dto.MetricFamily {
	type key struct {
		metric string
		labels string
	}
	totals := make(map[key]float64)
	labelSets := make(map[key][]*dto.LabelPair)
	metricTypes := make(map[string]dto.MetricType)

	for _, families := range perAgent {
		for name, mf := range families {
			if name != crossAZMetricName && name != sameAZMetricName && name != unattributedMetricName {
				continue
			}
			metricTypes[name] = mf.GetType()
			for _, m := range mf.GetMetric() {
				k := key{metric: name, labels: labelKey(m.GetLabel())}
				totals[k] += m.GetCounter().GetValue()
				labelSets[k] = m.GetLabel()
			}
		}
	}

	merged := make(map[string]*dto.MetricFamily)
	for k, total := range totals {
		mf, ok := merged[k.metric]
		if !ok {
			name := k.metric
			mtype := metricTypes[k.metric]
			mf = &dto.MetricFamily{Name: &name, Type: &mtype}
			merged[k.metric] = mf
		}
		value := total
		mf.Metric = append(mf.Metric, &dto.Metric{
			Label:   labelSets[k],
			Counter: &dto.Counter{Value: &value},
		})
	}
	return merged
}

func labelKey(pairs []*dto.LabelPair) string {
	// Sort by name so the key is independent of the caller's label order — expfmt parsing
	// happens to produce alphabetical order already, but relying on that implicitly would make
	// this fragile against any future non-expfmt caller (e.g. hand-built metrics in tests).
	sorted := make([]*dto.LabelPair, len(pairs))
	copy(sorted, pairs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].GetName() < sorted[j].GetName() })

	s := ""
	for _, p := range sorted {
		s += p.GetName() + "=" + p.GetValue() + ";"
	}
	return s
}
