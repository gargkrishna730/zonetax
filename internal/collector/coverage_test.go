package collector

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	dto "github.com/prometheus/client_model/go"

	"github.com/gargkrishna730/zonetax/internal/scrape"
)

func plainNode(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func TestComputeCoverageAllNodesMeasured(t *testing.T) {
	cs := fake.NewSimpleClientset(plainNode("n1"), plainNode("n2"))
	targets := []scrape.Target{{NodeName: "n1"}, {NodeName: "n2"}}
	results := []scrape.Result{
		{Target: scrape.Target{NodeName: "n1"}},
		{Target: scrape.Target{NodeName: "n2"}},
	}

	cov := computeCoverage(context.Background(), cs, targets, results)
	if !cov.Complete() {
		t.Errorf("expected complete coverage, got %+v", cov)
	}
	if cov.NodesTotal != 2 || cov.AgentsScraped != 2 {
		t.Errorf("got %+v, want 2 nodes / 2 scraped", cov)
	}
	if len(cov.UnmeasuredNodes) != 0 {
		t.Errorf("unmeasured = %v, want none", cov.UnmeasuredNodes)
	}
}

// The real-cluster case: an agent stuck Pending on a memory-full node means that node is never
// measured. That must be reported, not silently treated as zero traffic.
func TestComputeCoveragePendingAgentIsReported(t *testing.T) {
	cs := fake.NewSimpleClientset(plainNode("n1"), plainNode("n2"), plainNode("full-node"))
	// Only two agents are Running, so DiscoverAgents never returned a target for full-node.
	targets := []scrape.Target{{NodeName: "n1"}, {NodeName: "n2"}}
	results := []scrape.Result{
		{Target: scrape.Target{NodeName: "n1"}},
		{Target: scrape.Target{NodeName: "n2"}},
	}

	cov := computeCoverage(context.Background(), cs, targets, results)
	if cov.Complete() {
		t.Error("coverage must not be reported complete when a node has no agent")
	}
	if cov.NodesTotal != 3 {
		t.Errorf("NodesTotal = %d, want 3", cov.NodesTotal)
	}
	if len(cov.UnmeasuredNodes) != 1 || cov.UnmeasuredNodes[0] != "full-node" {
		t.Errorf("UnmeasuredNodes = %v, want [full-node]", cov.UnmeasuredNodes)
	}
}

// A scrape that errors is a measurement gap too, even though the agent pod exists.
func TestComputeCoverageFailedScrapeCounted(t *testing.T) {
	cs := fake.NewSimpleClientset(plainNode("n1"), plainNode("n2"))
	targets := []scrape.Target{{NodeName: "n1"}, {NodeName: "n2"}}
	results := []scrape.Result{
		{Target: scrape.Target{NodeName: "n1"}},
		{Target: scrape.Target{NodeName: "n2"}, Err: context.DeadlineExceeded},
	}

	cov := computeCoverage(context.Background(), cs, targets, results)
	if cov.AgentsFailed != 1 {
		t.Errorf("AgentsFailed = %d, want 1", cov.AgentsFailed)
	}
	if cov.Complete() {
		t.Error("coverage must not be complete when a scrape failed")
	}
	if len(cov.UnmeasuredNodes) != 1 || cov.UnmeasuredNodes[0] != "n2" {
		t.Errorf("UnmeasuredNodes = %v, want [n2]", cov.UnmeasuredNodes)
	}
}

// Empty cluster/no data must not claim completeness.
func TestComputeCoverageNoAgents(t *testing.T) {
	cs := fake.NewSimpleClientset(plainNode("n1"))
	cov := computeCoverage(context.Background(), cs, nil, nil)
	if cov.Complete() {
		t.Error("coverage with zero agents must not be complete")
	}
	if len(cov.UnmeasuredNodes) != 1 {
		t.Errorf("UnmeasuredNodes = %v, want [n1]", cov.UnmeasuredNodes)
	}
}

func accountingFamily(v float64) map[string]*dto.MetricFamily {
	name := "zonetax_agent_byte_accounting_enabled"
	return map[string]*dto.MetricFamily{name: {Name: &name, Metric: []*dto.Metric{{Gauge: &dto.Gauge{Value: &v}}}}}
}

// An agent that is scraped fine but cannot count bytes has measured nothing: its node's cost is
// unknown, so coverage must not be complete and it must not count as measured.
func TestComputeCoverageNoByteAccounting(t *testing.T) {
	cs := fake.NewSimpleClientset(plainNode("n1"), plainNode("n2"), plainNode("n3"))
	targets := []scrape.Target{{NodeName: "n1"}, {NodeName: "n2"}, {NodeName: "n3"}}
	results := []scrape.Result{
		{Target: scrape.Target{NodeName: "n1"}, Metrics: accountingFamily(1)},
		{Target: scrape.Target{NodeName: "n2"}, Metrics: accountingFamily(0)},
		{Target: scrape.Target{NodeName: "n3"}, Metrics: accountingFamily(-1)}, // not yet known: not flagged
	}

	cov := computeCoverage(context.Background(), cs, targets, results)
	if cov.Complete() {
		t.Error("coverage must not be complete when a node has byte accounting off")
	}
	if len(cov.NodesWithoutByteAccounting) != 1 || cov.NodesWithoutByteAccounting[0] != "n2" {
		t.Errorf("NodesWithoutByteAccounting = %v, want [n2]", cov.NodesWithoutByteAccounting)
	}
	if cov.Measured() != 2 {
		t.Errorf("Measured() = %d, want 2", cov.Measured())
	}
	if len(cov.UnmeasuredNodes) != 0 {
		t.Errorf("UnmeasuredNodes = %v, want none (n2 was scraped)", cov.UnmeasuredNodes)
	}
}

// Agents from before the metric existed don't export it; that must not be read as "off".
func TestByteAccountingOffIgnoresMissingMetric(t *testing.T) {
	if byteAccountingOff(nil) {
		t.Error("missing metric must not count as accounting off")
	}
}

// Two agent pods on one node during a rollout must list the node once, sorted.
func TestComputeCoverageNoByteAccountingDeduped(t *testing.T) {
	cs := fake.NewSimpleClientset(plainNode("a"), plainNode("b"))
	results := []scrape.Result{
		{Target: scrape.Target{NodeName: "b"}, Metrics: accountingFamily(0)},
		{Target: scrape.Target{NodeName: "b"}, Metrics: accountingFamily(0)},
		{Target: scrape.Target{NodeName: "a"}, Metrics: accountingFamily(0)},
	}
	cov := computeCoverage(context.Background(), cs, nil, results)
	if got := cov.NodesWithoutByteAccounting; len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("NodesWithoutByteAccounting = %v, want [a b]", got)
	}
	if cov.Measured() != 0 {
		t.Errorf("Measured() = %d, want 0 (all three scraped agents are off)", cov.Measured())
	}
}
