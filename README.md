# ZoneTax

**See the cross-AZ "tax" your Kubernetes cluster is paying — before it hits your cloud bill.**

Cross-availability-zone (cross-AZ) network traffic is one of the most common silent cost leaks in
Kubernetes clusters. AWS charges ~$0.01/GB in each direction (so effectively $0.02/GB round trip)
for traffic that crosses AZ boundaries — and by the time it shows up in Cost Explorer, it's already
hours or days too late to catch the pod that caused it.

ZoneTax is a lightweight, Kubernetes-native tool that:

- 🔍 **Detects** cross-AZ traffic in real time via an in-cluster DaemonSet agent
- 💰 **Prices it** using a versioned AWS pricing table, billed the way AWS actually bills (both directions)
- 📊 **Visualizes** it as a live flow map — which namespaces/workloads are paying the "zone tax"
- 📈 **Exports Prometheus metrics** (costed, with measurement-coverage signals) so you can alert with the Prometheus/Alertmanager you already run
- 🖥️ **CLI** for quick `zonetax top` / `zonetax report` checks without opening a dashboard

<picture>
  <source media="(prefers-color-scheme: light)" srcset="./docs/assets/dashboard-light.png">
  <img alt="ZoneTax dashboard: cross-AZ spend, projected daily cost, spend over time and the zone traffic map" src="./docs/assets/dashboard-dark.png">
</picture>

*Live data from a real 3-AZ EKS cluster. Dark and light themes, colour-blind-safe cost scale,
fully keyboard accessible (WCAG 2.2 AA, 0 axe violations).*

**Accuracy:** controlled tests on a real 3-AZ cluster measure within 1% of the bytes actually sent (upload, download, and through Services). See [docs/accuracy.md](./docs/accuracy.md).

**How it was built** (and the three counting bugs that made an earlier accuracy claim worthless): [docs/blog/building-zonetax.md](./docs/blog/building-zonetax.md).

## Status

🚀 [Latest release](https://github.com/gargkrishna730/zonetax/releases/latest). Scope is deliberately narrow: **AWS/EKS, cross-AZ pod-to-pod traffic**, measured via conntrack. See [ROADMAP.md](./ROADMAP.md) for what's intentionally out and why.

## Does ZoneTax cost anything to run?

Compute-wise: the agent (DaemonSet) and collector are lightweight Go binaries — default requests
are 50m CPU / 64Mi memory per agent pod and 100m CPU / 192Mi memory for the single collector pod
(see [values.yaml](./deploy/helm/zonetax/values.yaml)), well within what most clusters have spare.
The collector's footprint scales with node count and route cardinality rather than traffic volume:
on a 5-node cluster with ~92 routes it sits around 260Mi with peaks to 325Mi against its 512Mi
default limit, so larger clusters should raise `collector.resources.limits.memory`.

Network-wise (the more interesting question, since ZoneTax measures cross-AZ *network* cost):
the agent only reads a local kernel file (`/proc/net/nf_conntrack`) — zero network traffic. The
collector periodically scrapes each agent's `/metrics` endpoint over HTTP, and if a scrape
happens to cross an AZ boundary, that traffic is technically billable like any other cross-AZ
traffic. Measured live against a real 3-AZ EKS cluster: this overhead comes out to
**~$0.0002/day (~$0.007/month)** — about **0.012%** of the real cross-AZ spend the same cluster's
workloads generate. See "How data collection actually works" below for why it stays this small.

## Why not just use Kubecost / OpenCost?

[OpenCost](https://github.com/opencost/opencost) is the standard for k8s cost allocation, but
zone-level network cost attribution is a known, currently-open gap
([opencost#2464](https://github.com/opencost/opencost/issues/2464)). ZoneTax is a focused,
single-purpose tool that does one thing well — cross-AZ cost visibility, live, out of the box —
rather than being a bolt-on feature of a broader FinOps platform. It's not a replacement for
OpenCost; it's a companion tool you can run alongside it.

## How it works

```
┌─────────────────────────────────────────────────────────┐
│                        Kubernetes Cluster                 │
│                                                             │
│  ┌──────────┐   ┌──────────┐   ┌──────────┐               │
│  │  Node A   │   │  Node B   │   │  Node C   │  AZ: us-east-1a/b/c
│  │  (AZ-a)   │   │  (AZ-b)   │   │  (AZ-c)   │               │
│  │           │   │           │   │           │               │
│  │ [agent]   │   │ [agent]   │   │ [agent]   │  DaemonSet:   │
│  │ conntrack │   │ conntrack │   │ conntrack │  samples flows│
│  │ sampling  │   │ sampling  │   │ sampling  │  → pod → AZ   │
│  └────┬─────┘   └────┬─────┘   └────┬─────┘               │
│       │              │              │                      │
│       └──────────────┴──────────────┘                      │
│                      │  /metrics (Prometheus)               │
│              ┌───────▼────────┐                             │
│              │   Collector     │  Aggregates AZ-pair bytes   │
│              │  + pricing table│  Applies cloud/region cost  │
│              │  + REST API     │                             │
│              └───────┬────────┘                             │
│                      │                                       │
│         ┌────────────┴────────────┐                         │
│    ┌────▼─────┐              ┌────▼─────┐                   │
│    │   UI      │              │  CLI      │                  │
│    │ (Sankey    │              │ zonetax   │                  │
│    │  flow map) │              │ top/report│                  │
│    └───────────┘              └───────────┘                  │
└─────────────────────────────────────────────────────────┘
```

See [docs/architecture.md](./docs/architecture.md) for details.

**🗺️ [Explore the interactive architecture map](https://gargkrishna730.github.io/zonetax/architecture/)**: every
component, file and API endpoint with a plain-English description, the connections between them,
and a guided walkthrough of how a packet becomes a dollar figure. Runs in your browser, nothing to
install. (Generated with [Floorplan](https://github.com/haydenschmitty/floorplan).)

### How data collection actually works (and why it's not itself a cost problem)

- The **agent** runs as a DaemonSet (one pod per node) and reads `/proc/net/nf_conntrack` —
  a file the Linux kernel already maintains locally on that node. This is a **local read, not a
  network call** — sampling every 15s costs zero network bytes and zero AWS spend.
- The **collector** (a single pod) periodically scrapes each agent's tiny Prometheus `/metrics`
  endpoint over HTTP (every 30s by default). This step *is* real network traffic, and if the
  collector pod happens to land in a different AZ than an agent pod, that scrape traffic is
  technically billable cross-AZ traffic like anything else.

**How small is that, really?** Measured live against a real 3-AZ EKS cluster over a 28-hour
session: ZoneTax's own collector→agent scrape traffic extrapolates to **~11 MB/day, ~$0.0002/day
(~$0.007/month)** — about **0.012%** of the real ~$1.94/day cross-AZ spend the same cluster's
actual workloads were generating over the same window. It's this small by construction, not luck:
`/metrics` responses are a few KB of plain text (byte counters + labels, nothing payload-heavy),
the scrape cadence is deliberately infrequent (30s, not per-request), and it's one collector
talking to a handful of agents (N pods), not N-to-N traffic.

One honest nuance: ZoneTax doesn't exclude its own traffic from what it reports — you can see
`zonetax-collector → zonetax-agent` show up as its own row in the dashboard if you look. That's
intentional (a cost tool shouldn't have a blind spot for its own footprint), but worth knowing so
you're not confused seeing ZoneTax's own name in its own numbers.

## Quickstart

**Helm** (recommended):

```bash
helm repo add zonetax https://gargkrishna730.github.io/zonetax
helm install zonetax zonetax/zonetax -n zonetax --create-namespace
```

**Plain kubectl** (same resources, generated from the Helm chart):

```bash
kubectl apply -f https://github.com/gargkrishna730/zonetax/releases/latest/download/install.yaml
```

**Keep history across restarts** (optional, recommended): cost history is always saved to the
collector's `/data` volume every 5 minutes and on shutdown. By default that is an `emptyDir`
(survives crashes, not pod replacement). For a volume that survives rollouts and node moves:

```bash
helm install zonetax zonetax/zonetax -n zonetax --create-namespace \
  --set collector.persistence.enabled=true   # 1Gi PVC, e.g. EBS gp3 ~ $0.08/month
```

Time the collector was down shows as "no data", never as $0, and is never back-filled.

**Cloud and region** are auto-detected from the cluster's node labels
(`topology.kubernetes.io/region`) and `spec.providerID`, so there is nothing to configure.
Override only if your nodes aren't labelled:

```bash
helm install zonetax zonetax/zonetax -n zonetax --create-namespace \
  --set cloud.region=us-west-2
```

If the region can't be determined it is reported as unknown and the cloud-level default rate is
used, rather than silently claiming a region your cluster isn't in.

> **Azure:** Microsoft removed cross-AZ data transfer charges in May 2024, so there is no
> cross-zone cost to report there. ZoneTax targets AWS today.

**Measurement coverage:** the agent runs as a DaemonSet, and a node without a running agent is
not measured. The `/api/v1/costs` response includes a `coverage` block
(`nodes_total`, `nodes_measured`, `unmeasured_nodes`, `complete`) so partial measurement is
visible instead of looking like zero traffic. If an agent can't be scheduled (e.g. a node with
no spare memory), set `agent.priorityClassName=system-node-critical` so the scheduler can
preempt a lower-priority pod.

**Open the dashboard:**

```bash
kubectl -n zonetax port-forward svc/zonetax-collector 8080:8080
# then open http://localhost:8080
```

## Monitoring and alerting

ZoneTax ships no notifier of its own. The collector exposes costed metrics at `/metrics`, so you
alert with the Prometheus and Alertmanager you already run:

| Metric | Meaning |
|---|---|
| `zonetax_cross_az_cost_usd` | Cross-AZ spend for the current window |
| `zonetax_cross_az_gb` | Volume behind that cost |
| `zonetax_route_cross_az_cost_usd` | Same, broken down by zone pair and workload pair |
| `zonetax_unattributed_gb` | Seen but not attributable to two in-cluster pods (not costed) |
| `zonetax_effective_price_per_gb_usd` | Rate applied, labelled by `cloud` and `region` |
| `zonetax_nodes_total` / `zonetax_nodes_measured` | How much of the cluster was measured |
| `zonetax_coverage_complete` | `1` only if every node reported |

The agents separately expose raw byte counters (`zonetax_agent_*_bytes_total`) with no cost math.

```yaml
# Alert on sustained cross-AZ spend, but only while measurement is complete, so a dead agent
# can't look like a cost change in either direction.
- alert: CrossAZSpendHigh
  expr: zonetax_cross_az_cost_usd > 1 and zonetax_coverage_complete == 1
  for: 15m

# Separately, tell me when ZoneTax itself has stopped seeing the whole cluster.
- alert: ZoneTaxCoverageIncomplete
  expr: zonetax_coverage_complete == 0
  for: 15m
```

The second alert matters: cost metrics from a partially-measured cluster understate reality, and
without it a drop in reported spend is ambiguous. ZoneTax reports missing data as missing rather
than as `$0`, and these gauges are how that reaches your alerting.

## CLI

A small terminal client for the same data. Download a binary from
[Releases](https://github.com/gargkrishna730/zonetax/releases) or `go install
github.com/gargkrishna730/zonetax/cmd/zonetax@latest`.

```bash
kubectl -n zonetax port-forward svc/zonetax-collector 8080:8080 &

zonetax top                 # top 10 cross-AZ routes by cost, last 24h
zonetax top --range 1h -n 20
zonetax report --range 7d   # totals, zone-pair breakdown, hourly cost
zonetax top --json          # raw API JSON for scripts
```

Ranges: `15m`, `1h`, `6h`, `24h`, `7d`. Use `--url` or `ZONETAX_URL` if the collector is not on
`localhost:8080`. Partial windows and hours with no data are labeled as such, never shown as $0.

## Development

Requires Go 1.25+, Node 22, Helm.

```bash
git clone https://github.com/gargkrishna730/zonetax.git
cd zonetax
(cd ui/app && npm ci && npm run build)   # collector embeds the UI
go build ./... && go test ./...
./hack/gen-manifests.sh                  # after any change under deploy/helm
```

**Releasing:** push a tag `vX.Y.Z`. CI builds multi-arch images, CLI binaries, the chart, the
raw manifest, and updates the Helm repo.

## License

[Apache 2.0](./LICENSE)

## Contributing

Contributions welcome once the core M1 milestone (agent traffic capture) lands. See
[ROADMAP.md](./ROADMAP.md) for current status and [CONTRIBUTING.md](./CONTRIBUTING.md).
