// Command agent runs as a Kubernetes DaemonSet, sampling conntrack flows on its node and
// exposing cross-AZ / same-AZ byte-count metrics for the collector to scrape. It intentionally
// does no cost math — see internal/pricing and cmd/collector for that.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/gargkrishna730/zonetax/internal/aggregator"
	"github.com/gargkrishna730/zonetax/internal/conntrack"
	"github.com/gargkrishna730/zonetax/internal/deltatrack"
	"github.com/gargkrishna730/zonetax/internal/metrics"
	"github.com/gargkrishna730/zonetax/internal/podindex"
)

const (
	// conntrackPath is where the Linux kernel exposes the connection tracking table. The
	// container must mount the host's /proc (or run with hostNetwork + hostPID as appropriate)
	// for this path to reflect the node's real conntrack state — see the Helm chart.
	conntrackPath = "/proc/net/nf_conntrack"

	defaultSampleInterval = 15 * time.Second

	// Values of the byte_accounting_enabled gauge.
	accountingUnknown = -1
	accountingOff     = 0
	accountingOn      = 1
)

func main() {
	nodeName := os.Getenv("NODE_NAME")
	if nodeName == "" {
		log.Println("warning: NODE_NAME env var not set; run via the Helm chart's DaemonSet template")
	}

	sampleInterval := defaultSampleInterval
	if v := os.Getenv("SAMPLE_INTERVAL_SECONDS"); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			sampleInterval = time.Duration(secs) * time.Second
		} else {
			log.Printf("warning: ignoring invalid SAMPLE_INTERVAL_SECONDS=%q", v)
		}
	}

	reg := prometheus.NewRegistry()
	metrics.MustRegister(reg)

	// Check at startup so a node that can't count bytes is flagged in the log immediately,
	// rather than silently reporting $0 forever.
	acct := &accountingTracker{last: accountingUnknown}
	metrics.ByteAccountingEnabled.Set(accountingUnknown)
	if flows, err := readFlows(); err != nil {
		log.Printf("warning: cannot read %s at startup: %v", conntrackPath, err)
	} else if acct.observe(flows) == accountingUnknown {
		log.Printf("conntrack table is empty; byte accounting will be checked on the next sample")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	store, err := buildPodIndex(ctx)
	if err != nil {
		// A missing/unsynced pod index means every flow is unattributable. Fail loudly rather
		// than silently emitting empty metrics that would look like "zero cross-AZ traffic".
		log.Fatalf("failed to build pod/node index: %v", err)
	}

	go runSampleLoop(ctx, store, acct, sampleInterval, nodeName)

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))

	addr := ":9090"
	srv := &http.Server{Addr: addr, Handler: mux}
	log.Printf("zonetax-agent starting on %s (node=%s, sample_interval=%s)", addr, nodeName, sampleInterval)

	go func() {
		<-ctx.Done()
		log.Println("shutting down")
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		srv.Shutdown(shutdownCtx)
	}()

	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}

// buildPodIndex constructs the in-cluster pod/node index via the in-cluster kubeconfig. Kept as
// its own function so main stays readable and so a future local-dev mode (out-of-cluster
// kubeconfig) has an obvious single place to branch.
func buildPodIndex(ctx context.Context) (*podindex.Store, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	// 10 minute informer resync as a safety net against missed watch events; event handlers
	// keep the store current in near-real-time in the common case.
	return podindex.NewInformerStore(ctx, clientset, 10*time.Minute)
}

// runSampleLoop periodically reads conntrack, aggregates flows by AZ pair, and records results
// into the Prometheus metrics. Runs until ctx is cancelled. A single *deltatrack.Tracker is
// shared across every tick of this loop's lifetime — it must persist for the life of the
// process, since it holds the "last seen bytes" baseline each subsequent sample diffs against
// (see deltatrack's package doc for why this is required at all: conntrack's byte counters are
// cumulative-per-connection, not per-sample, and directly Add()-ing them double/triple/N-counts
// any connection that outlives one sample interval).
func runSampleLoop(ctx context.Context, store *podindex.Store, acct *accountingTracker, interval time.Duration, localNode string) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	tracker := deltatrack.New()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := sampleOnce(store, tracker, acct, localNode); err != nil {
				log.Printf("sample error: %v", err)
			}
		}
	}
}

func sampleOnce(store *podindex.Store, tracker *deltatrack.Tracker, acct *accountingTracker, localNode string) error {
	timer := prometheus.NewTimer(metrics.SampleDurationSeconds)
	defer timer.ObserveDuration()

	flows, err := readFlows()
	if err != nil {
		return err
	}
	acct.observe(flows)
	// Rewrite each flow's OrigBytes from "cumulative since connection open" to "bytes since
	// last sample" BEFORE aggregation — the aggregator/metrics layers have no concept of
	// sampling history and must receive true per-interval deltas to report accurate cost.
	flows = tracker.ApplyFlowDeltas(flows)

	out := aggregator.Aggregate(flows, store.Lookup, localNode)
	if out.Unresolved > 0 {
		metrics.UnresolvedFlowsTotal.Add(float64(out.Unresolved))
	}
	if out.UnattributedBytes > 0 {
		metrics.UnattributedBytesTotal.Add(float64(out.UnattributedBytes))
	}
	if out.NoBytes > 0 {
		metrics.FlowsWithoutBytesTotal.Add(float64(out.NoBytes))
	}

	for _, r := range out.Results {
		if r.CrossAZ() {
			metrics.CrossAZBytesTotal.WithLabelValues(r.SrcZone, r.DstZone, r.SrcNamespace, r.SrcWorkload, r.DstNamespace, r.DstWorkload).Add(float64(r.Bytes))
		} else {
			metrics.SameAZBytesTotal.WithLabelValues(r.SrcZone, r.SrcNamespace, r.SrcWorkload).Add(float64(r.Bytes))
		}
	}
	return nil
}

func readFlows() ([]conntrack.Flow, error) {
	f, err := os.Open(conntrackPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return conntrack.ParseReader(f)
}

// acctSysctlPath is the kernel setting itself. With hostNetwork it reflects the node's network
// namespace, so it is the authoritative answer: flows alone mislead in both directions (flows
// opened before the sysctl was set never get counters; flows opened before it was turned off
// keep theirs).
var acctSysctlPath = "/proc/sys/net/netfilter/nf_conntrack_acct"

// readAcctSysctl returns the kernel setting, or ok=false if it can't be read or parsed.
func readAcctSysctl() (state int, ok bool) {
	b, err := os.ReadFile(acctSysctlPath)
	if err != nil {
		return accountingUnknown, false
	}
	switch strings.TrimSpace(string(b)) {
	case "0":
		return accountingOff, true
	case "1":
		return accountingOn, true
	}
	return accountingUnknown, false
}

// byteAccountingState reports whether the kernel is counting bytes, judged from one sample.
// Used only when the sysctl can't be read. Any flow with byte counts means accounting is on;
// an empty table tells us nothing.
func byteAccountingState(flows []conntrack.Flow) int {
	if len(flows) == 0 {
		return accountingUnknown
	}
	for _, f := range flows {
		if f.HasByteAccounting() {
			return accountingOn
		}
	}
	return accountingOff
}

// accountingTracker publishes the byte-accounting state and logs only when it changes, so a
// node with accounting off warns once instead of every 15s.
type accountingTracker struct{ last int }

func (a *accountingTracker) observe(flows []conntrack.Flow) int {
	state, ok := readAcctSysctl()
	if !ok {
		state = byteAccountingState(flows)
	}
	if state == accountingUnknown || state == a.last {
		return state
	}
	a.last = state
	metrics.ByteAccountingEnabled.Set(float64(state))
	if state == accountingOff {
		log.Printf("WARNING: kernel conntrack byte accounting is OFF on this node; its traffic cost is UNKNOWN, not $0. " +
			"Fix: sysctl -w net.netfilter.nf_conntrack_acct=1 (the Helm chart's init container normally sets this)")
	} else {
		log.Printf("kernel conntrack byte accounting is on")
	}
	return state
}
