# Progress log

Chronological record of how ZoneTax was built and why. Append new entries at the bottom.
For the quick brief, see [AGENTS.md](../AGENTS.md). For milestone detail, see [ROADMAP.md](../ROADMAP.md).

## Timeline

```mermaid
timeline
  title ZoneTax build history
  2026-09-02 : Idea + brainstorm : M0 scaffold : M1 agent conntrack sampling
  2026-09-03 : M2 cost engine + REST API : Multiarch GHCR CI : M3 first UI (Sankey)
  2026-09-04 : UI rewrites, React + React Flow SPA : ~80x overcount found and fixed (deltatrack)
  2026-09-05 : History API + observability redesign : Drill-down panel : Vitest added
  2026-09-06 : Cross-AZ Service Map redesign : /api/v1/map : Filter + incomplete-window bugs fixed
  2026-09-07 : Removed internal names : Cost FAQ in README : Demo GIF
  2026-09-08 : Agreed next plan, Helm repo publish, CLI, raw manifests
  2026-10-03 : Moved to Jcode, AGENTS.md + PROGRESS.md : CLI (M5) : Helm repo + raw manifests + release workflow : Collector memory fix
  2026-10-04 : UI revamp, light theme, accessibility : v0.3.0 : cluster cost fix $2.32 to $0.03/day
  2026-10-06 : End-to-end QA : 10 bugs fixed (double counting, downloads, restart spike) : v0.4.0-v0.6.1
```

## Key decisions

| Decision | Why |
|---|---|
| conntrack, not eBPF | Measures within 1% of bytes sent; residual is header overhead AWS bills too. eBPF adds kernel/privilege burden for no accuracy gain |
| Node labels for AZ, not IMDS | No extra IAM, no cloud-specific code |
| Agent emits raw bytes only, collector prices | Keep agent dumb and fast, one place for pricing |
| Cross-AZ priced both directions ($0.02/GB effective) | Matches how AWS bills; single-direction was a 2x undercount |
| React + @xyflow/react instead of hand-rolled D3/SVG | Five SVG iterations failed on drag/zoom. Delegate to a graph library |
| Persistent drill-down panel, not tooltips | Tooltips cap at top-5 and cannot be clicked into |
| Snapshot diffing for history | Collector totals are cumulative counters |
| Honest `has_data` / `complete` flags | Never fabricate or extrapolate missing windows |
| ZoneTax counts its own scrape traffic | A cost tool should not hide its own footprint (~$0.0002/day measured) |
| Raw manifests generated from Helm (planned) | Avoid two hand-maintained copies drifting |

## Accuracy vs AWS billing

- Pre-fix: ~$173/day extrapolated vs ~$2.13/day AWS (`DataTransfer-Regional-Bytes`), ~80x.
- Root cause: conntrack `bytes=` is cumulative per connection lifetime, was re-added every tick.
- Post-fix: ~$8.35/day on a 10-min sample, ~4x. Residual explained by AWS figure being
  account-wide and short-sample extrapolation. A proper 24h comparison was requested on
  2026-09-07; the README FAQ cites ~$1.94/day real spend over a 28h session.

## Known open items

- Alerting (M4) not started.
- DaemonSet rollouts can stall on memory-pressured nodes (delete pods manually).

## Session log

### 2026-10-03 (Jcode)
Previous Hermes session (2026-09-02 to 2026-09-24, ~3500 messages) exhausted its context. Recovered
state from the Hermes session DB, wrote `AGENTS.md` (auto-loaded brief) and this file so future
sessions start with full context. Next: Helm repo publish, then CLI, then generated manifests.

### 2026-10-03 (Jcode, part 2): CLI, Helm, release
- `cmd/zonetax` CLI (`top`, `report`, `version`), tests against a fake collector.
- Found live: collector up 25 days at its 256Mi limit, all agent scrapes timing out, `/costs`
  taking ~60s. Cause: history kept every 30s snapshot for 7 days (~20k, each with a route map).
  Fix: snapshots older than 1h downsampled to 5-min slots (~2k for 7d), plus GOMEMLIMIT.
- `release.yml` on tag publishes CLI binaries, chart, install.yaml, and the gh-pages Helm index.
- `hack/gen-manifests.sh` generates `deploy/manifests/install.yaml`, CI drift check.
- Chart: image tag defaults to appVersion (was `latest`), explicit namespaces.
- Released **v0.1.0**: GitHub Release (4 CLI binaries, chart, install.yaml, checksums), images
  tagged 0.1.0, Helm repo on GitHub Pages. Verified as a new user: `helm repo add` + `search` +
  `template` (pinned 0.1.0 images), install.yaml kubectl dry-run, downloaded CLI binary runs.

### 2026-10-03 (part 3): persistent history, v0.2.0
- History saved to `/data/history.json.gz` every 5 min + on shutdown, reloaded on start.
  7 days x 40 routes measured at ~0.7 MB. emptyDir default, `collector.persistence.enabled` PVC.
- Downtime is a gap marker: fully-down hours = no data, partly-down = partial, never back-filled.
- Found while designing it: history diffed raw merged agent totals, so one failed agent scrape
  made the next cycle look like a counter reset (fake spike). Now per-agent observed deltas.
- Found deploying it: switching an existing Deployment to `type: Recreate` is rejected by the
  API server; used RollingUpdate maxSurge 0 instead. `--reuse-values` dropped the new `size`
  default (PVC rendered "0"); template now defaults to 1Gi.
- Live test on dev: deleted the collector pod, new pod logged "restored history", history start
  unchanged, totals continued (371 MB -> 405 MB), 15m window across restart = incomplete.
- Follow-up live checks: a window ending between the last periodic save and the pod kill had
  routes (so the shutdown save ran); a window inside history spanning the restart is
  complete=false, while windows entirely before or after it are complete=true.

### 2026-10-04: accuracy check + UI revamp, v0.3.0
- Accuracy: ZoneTax $2.017/day vs AWS $2.094/day for this cluster's EC2 instances (-3.7%),
  using Cost Explorer per-resource data (`docs/accuracy.md`). Earlier "4x" came from comparing a
  10-minute sample against the account-wide total.
- UI audit before: axe passed, but legend colours did not match the map, red/green scale not
  colour-blind safe, partial windows painted every edge amber (cost hidden), spend chart hidden,
  table rows / map not keyboard reachable, no visible focus, sub-cent noise ($0.004897).
- After: single magma-style cost scale (contrast-tested), dark + light themes, KPI cards with
  projected per day/month, promoted spend chart, layered workload map, simpler filters, full
  keyboard support. axe 0 violations dark + light on the deployed build; colour-blindness
  simulation checked; no horizontal overflow at 390 px.

### 2026-10-06: end-to-end QA, v0.4.0 to v0.6.1
Full QA against the live cluster (plan: docs/qa/qa-plan.md, results: docs/qa/report-2026-10-06.md).
Ten bugs found and fixed, including three that made the numbers wrong:
- every cross-node connection counted twice (1 GiB read as 2.16 GB),
- downloads not counted at all (1 GiB read as 0.003 GB),
- agent restarts reporting ~4 GB of fake traffic from pre-existing connections.
These first two partly cancelled out, which is why the earlier "within 4% of the AWS bill" looked
good; that claim is corrected in docs/accuracy.md. After the fixes, controlled tests measure
within 1%. Also: traffic via Services and node IPs is now attributed, unattributed traffic is
reported instead of silently dropped, partial windows say how much time was missed, the agent
DaemonSet rollout no longer stalls, and the sticky header no longer overlaps the page.

## 2026-10-15 — Region auto-detection, coverage reporting, data validation

Reported symptom: a `us-west-2` install displayed `us-east-1`.

Root cause: `cmd/collector/main.go` defaulted `Region` to a hard-coded `"us-east-1"`, and
`CLOUD_REGION` was **never referenced in the Helm chart** — so no Helm install ever set it and
every deployment reported `us-east-1` regardless of location. Verified on the live collector,
whose only env vars were `GOMEMLIMIT` and `HISTORY_FILE`.

Dollar amounts were unaffected today (every AWS region in the table is $0.01/GB), but the region
lookup and the displayed region were wrong, and it would have become a real mispricing bug as
soon as a differently-priced region was added.

Fixes:
- `internal/clouddetect`: infer cloud + region from `spec.providerID` and
  `topology.kubernetes.io/{region,zone}`, with majority voting across nodes. RBAC already
  allowed node reads. Priority: env override > detection > cloud default with an **empty**
  region (never a fabricated one).
- `cloud.provider` / `cloud.region` exposed in `values.yaml`, empty = auto-detect. Default
  manifests unchanged.
- `costengine.Coverage` + `coverage` in `/api/v1/costs`: an agent had been Pending 4d5h, leaving
  1 of 5 nodes unmeasured with no way to tell that from "no traffic". Now reported explicitly
  and logged as `PARTIAL COVERAGE`.
- Fixed `TestStore_RestartKeepsHistoryAndMarksDowntime` and `TestStore_DowntimeMidHourIsPartial`,
  which were already failing on `main`: they anchored to a fixed 2026-10-01 date that had aged
  out of the 7-day retention window. Now relative to now via `recentBase()`.

Validation (live, 8 days of data): totals arithmetic exact ($0.27596 = 13.798 GB x $0.02),
169/169 history buckets populated, retention bound honoured, 2 edge buckets correctly flagged
incomplete, 7-day spend $0.2224 (~$0.032/day). The 2026-10-04 co-location fix has held 11 days.
`go test -race ./...` green, 82 UI tests pass, no manifest drift. Details in
`docs/qa/report-2026-10-15.md`.

Decision recorded: Azure will not be supported — Microsoft removed cross-AZ transfer charges in
May 2024, so there is no cost to report. GCP is viable but needs the billing model made
per-cloud first (sender-side only, billed per GiB, vs AWS both-directions per GB).

## 2026-10-15 (later) — Scope closed: AWS-only, conntrack, no alerting

Three things removed from the roadmap rather than built, each recorded as a reasoned non-goal in
`ROADMAP.md` so the decision survives rather than getting silently re-added.

**eBPF — dropped.** It was listed as a "possible v2" from the MVP days, but the premise no longer
holds. eBPF's selling point is accuracy, and conntrack sampling already measures within 1% of
bytes actually sent. The residual ~0.7% is TCP/IP header overhead, which is what AWS bills
anyway, so eBPF would observe the same wire bytes and produce the same number. Against zero
accuracy gain it would add kernel-version constraints, `CAP_BPF` and clang/libbpf tooling to an
agent that already needs `hostNetwork` (the main adoption barrier), and would mean rewriting the
one component whose correctness was hardest to earn — every serious counting bug found so far
lives in that path. What actually limits agreement with the AWS bill is attribution scope
(pod-to-pod), which eBPF wouldn't change.

**Other clouds and built-in alerting** were already settled earlier today; this pass made the
wording consistent everywhere.

Also cleaned up stale framing that no longer matched reality:
- `docs/architecture.md`: "Why conntrack over eBPF for MVP" rewritten as "Why conntrack, not
  eBPF", citing the measured results instead of "good enough".
- `ROADMAP.md`: M1 no longer claims accuracy validation is "still pending" (it was done weeks
  ago); M2's dangling "see Known limitations" pointer removed; "Non-goals (for now)" is now just
  "Non-goals"; the resolved conntrack-sysctl/distroless findings moved out of Known Limitations
  since they are fixed and shipped in the chart.
- Known limitations now reflect today's work: the unmeasured-node entry points at
  `agent.priorityClassName` and notes that coverage is reported via the API and
  `zonetax_coverage_complete`, and pod-to-pod attribution is stated as an explicit limitation.
- `README.md`: dropped "Early stage, AWS/EKS only for now" and "AWS first" in favour of stating
  the narrow scope deliberately.

Verified: all internal doc links and heading anchors resolve, 14 packages pass `go test -race`,
no manifest drift. Roadmap is now down to M6 (blog writeup).

## 2026-10-15 (later) — Measurement gap closed on the test cluster

Set `agent.priorityClassName=system-node-critical`. The agent that had been Pending for 8 days
on a memory-full node now runs, taking coverage from 4/5 to **5/5 nodes** and
`coverage.complete` from false to true. The `ZoneTaxCoverageIncomplete` alert added earlier the
same day went from firing to resolved.

Checked the premise before deploying: the node was at 98% memory requests but carried four
priority-0 pods, so a high-priority agent had something to preempt. The earlier "No preemption
victims found" event was a consequence of the agent having no priority itself, not of the node
being genuinely unpreemptable.

Confirmed the new agent measures rather than merely runs: its `/metrics` reports cross-AZ byte
counters for real flows on that node which had been invisible for 8 days. Counters climbed
smoothly from the priming baseline with no restart spike across a full DaemonSet replacement,
and persisted history survived (169 buckets, `history_start` unchanged).

Recorded in the dev values file rather than as a `--set` flag, so the cluster is reproducible
from the file (verified with `helm get values`).

## 2026-10-15 (later) — M6: build writeup. Roadmap empty.

Wrote `docs/blog/building-zonetax.md` (~2,000 words). Led with the failure rather than the
feature list, because that is the genuinely useful content: the early "within 4% of the AWS bill"
claim was worthless, since a 2x double-count and a near-total download undercount cancelled out
on that cluster's traffic mix. A plausible aggregate hid two large opposite errors.

Covers the $2.32/day → $0.03/day win, the three counting bugs and why only known-traffic testing
caught them, deleting the accuracy claim and replacing it with the honest 45% scope gap, the
region bug (hard-coded default plus a chart that never set the override), why the us-east-1 test
cluster made that fix hard to verify honestly, the 8-day silent coverage gap, and the reasoning
for cutting Azure/GCP/eBPF/Slack alerting.

Fact-checked every number against the repo before committing. Caught two of my own
overstatements in the draft: "months later" for the region bug (actually 9 days) and "first
cluster I pointed it at" (not supportable). Both corrected. Verified the install commands against
the live published Helm repo, and that all doc links and heading anchors resolve.

Also fixed a discoverability gap unrelated to the post: the repo had no topics and no homepage.
Both set (needed the personal-account token; `gh` defaults to the work account and 404s).

M6 was the last open roadmap item, so the roadmap is now empty. Future work should come from real
usage rather than the original milestone plan.

## 2026-10-15 (later) — v0.7.0 released; fixed stale images in install.yaml

Tagged v0.7.0 so the published chart finally carries the region auto-detection, coverage
reporting and `/metrics` work. Until this point the published chart was 0.6.1, meaning a fresh
install anywhere would still have hit the hard-coded-region bug and still shipped the dead
`alerting.*` values.

Verifying the release surfaced a separate bug in the release pipeline itself. The published
`install.yaml` had the 0.7.0 manifests but pinned both images to **0.1.0** — `Chart.yaml`'s
placeholder `appVersion`. The workflow uploaded the committed `install.yaml`, which
`hack/gen-manifests.sh` generates from that placeholder and which is never re-rendered at the
tag. So the Helm path got correct images while `kubectl apply -f install.yaml` got images from
the very first release. That had been true of every release to date.

Fixed by rendering `install.yaml` during the release with the tag's image tags, plus an assertion
that both images reference the release version so a mismatch fails the release rather than
publishing manifests pointing at the wrong images. Checked the assertion is not a no-op by
confirming it rejects the previous broken output.

Re-ran the release workflow against the existing tag (it accepts a `tag` input) rather than
burning a version number. Verified afterwards:

- Chart 0.7.0 on the Helm repo, with `cloud.*` and `collector.scrapeInterval*` present and
  `alerting:` gone.
- Images `0.7.0` exist in GHCR for both components, multi-arch (linux/amd64 + linux/arm64).
- Published `install.yaml` references `0.7.0` images and includes the new env wiring.
- Both install paths validate against a live cluster: `helm template` from the published repo
  renders the right images and honours `--set cloud.region`, and `kubectl apply --dry-run=server`
  of the published manifest accepts all 7 resources.

## 2026-10-15 (later) — Chart.yaml version placeholder fixed

`Chart.yaml` still carried `version`/`appVersion` of `0.1.0` from the very first release. The
release workflow overrides both from the tag, so published artifacts were correct, but these are
the values a clone-and-install uses — and `appVersion` is the default image tag. So
`kubectl apply -f deploy/manifests/install.yaml` from a checkout pulled first-release images.
CI's drift check actively enforced the stale rendering, so it could not be fixed by editing the
manifest alone.

Both bumped to 0.7.0 and `install.yaml` regenerated, with a comment explaining why the values
matter despite being overridden at release time.

Added a guard to the release workflow: it now fails if `Chart.yaml`'s version/appVersion don't
match the tag being released, since a manual bump is exactly the kind of step that gets
forgotten. Verified the guard's parsing both ways — it allows a matching tag and blocks a
mismatched one — rather than assuming it works.

Verified after the fix: the committed manifest references 0.7.0 images, both exist in GHCR
(HTTP 200), all 7 resources pass `kubectl apply --dry-run=server`, the generator is idempotent
(two runs produce identical output, so CI's drift check stays green), and all three touched YAML
files parse.

## 2026-10-17 — Data validation after 2 days unattended

Validated against the live cluster rather than by inspection. All 6 pods up 2 days with zero
restarts, Helm rev 23.

Healthy:
- Coverage still **5/5 nodes, complete=true** — the priority-class fix has held.
- Arithmetic exact: 3.4234 GB x $0.02 = $0.06847, matching the reported total to the cent.
- Per-route entries sum exactly to the reported total, and the Prometheus route series count
  matches the API entry count (54 = 54).
- History: 169/169 buckets with data, no gaps, 7-day retention honoured, rate a consistent
  $0.0200/GB, ~$0.031/day.
- No anomalies: top hourly volume 0.084 GB against a 0.069 GB median, zero spikes above 20x
  median. The restart-priming fix is holding across a 2-day window.
- 4 incomplete buckets, all correctly explained: the oldest (aging out of the window), two from
  the v0.7.0 deploy restarts on Oct 15, and the current partial hour.

Compared against the real AWS bill for 2026-10-16 (the last full day complete on both sides):
AWS billed 10.338 GB = 5.169 GB unique at $0.1034; ZoneTax reported 1.660 GB at $0.0332. That is
**-68%**, wider than the -45% recorded on 2026-10-05.

Checked whether that was a regression. It is not: the agents' own counters show 39% of all
observed bytes are unattributed (one endpoint not resolvable to an in-cluster pod), and the
counting invariants above all hold. The gap widened for the expected reason — the large
pod-to-pod flow that dominated the earlier comparison was fixed by co-locating the workload, so
what remains is increasingly traffic ZoneTax is not designed to attribute. Absolute difference
is about 7 cents a day.

Updated `docs/accuracy.md` with the fresh comparison (keeping the older one, labelled), and
corrected the ~45% figure in the unpublished blog post and HN draft so they don't go out with a
stale number.

## 2026-10-17 (later) — Re-verified accuracy with known traffic

Asked to confirm the data is correct. The consistency checks earlier today (arithmetic, sums,
no gaps, metrics matching the API) were all **necessary but not sufficient** — every one of them
would also have passed in v0.3.x while the counting was 2x wrong. Confirming correctness on that
basis would have repeated the original "within 4%" mistake.

There was also a specific hole in the morning's reasoning: the claim that the 39% unattributed
traffic is non-pod traffic would look identical to the pod index silently failing to resolve
endpoints. Consistency checks cannot tell those apart.

So it was re-verified with a known input. Two pods on nodes in different AZs (one node needed a
toleration for a `tier=backend` taint), exactly 1 GiB transferred:

- **1.0834 GB reported for 1.0737 GB sent: +0.90%**, consistent with the +0.7% recorded in the
  v0.4.0 controlled tests. Remaining error is TCP/IP header overhead, which AWS bills too.
- Attributed to `us-east-1c -> us-east-1a` with the correct namespace and pod at both ends, so
  pod-index resolution is working, not silently degraded.
- Counted **once** (1.0801 GB on the forward route plus 0.0015 GB of return ACKs), so the old
  per-node double counting has not regressed.
- Same-AZ control: 1 GiB between two pods on one node produced +0.0018 GB cross-AZ and
  +1.1772 GB same-AZ, with zero cross-AZ entries naming that pod. Non-billable traffic is not
  being costed.

Test namespace deleted afterwards. Recorded in `docs/accuracy.md`.

## 2026-10-17 (later) — Artifact Hub listing fixed via 0.7.1

The repository was added to Artifact Hub and the package appeared, but the listing was poor:
no README, license showing as None, category Networking instead of Monitoring, no maintainers,
and none of the custom links.

Cause: v0.7.0 was tagged *before* the `artifacthub.io/*` annotations were added, so the
published chart never carried them. Separately, Artifact Hub renders a README from inside the
chart directory and `deploy/helm/zonetax/README.md` did not exist, which is why the package page
was largely blank.

Added that chart README (install, what it does, measured accuracy and pod-to-pod scope, the
values people actually change, an alert example, requirements) and released 0.7.1.

Verified by downloading the published 0.7.1 tarball rather than trusting the release log: it
contains `zonetax/README.md` (3,960 bytes), `artifacthub.io/license: Apache-2.0`,
`artifacthub.io/category: monitoring-logging`, and the maintainers block. Both 0.7.1 images are
in GHCR.

Artifact Hub rescans on its own schedule, so the live listing still showed 0.7.0 immediately
after release; the corrected metadata is in the chart it will pick up.

## 2026-10-17 (later) — Artifact Hub listing verified; maintainers and ownership fixed

The scheduled recheck confirmed Artifact Hub rescanned and picked up 0.7.1:

| Field | Result |
|---|---|
| version | 0.7.1 |
| license | Apache-2.0 |
| category | 4 (Monitoring and logging) |
| readme | 3,960 chars |
| links | source, How it was built, Accuracy methodology |

One field was still wrong: `maintainers` came back `null`. Comparing against a chart that
renders maintainers correctly showed why — Artifact Hub keys them by **email** and drops entries
without one, so the name-plus-url entry was silently ignored. Added the email (already public in
the README, CV and portfolio).

Also claimed the repository: `artifacthub-repo.yml` is now written to the gh-pages root during
release, which is what makes the listing show as a verified publisher rather than an anonymous
entry. Repository ID came from the Artifact Hub API.

Worth noting for future workflow edits: the first attempt wrote that file with a heredoc inside
an indented workflow block, which carries the indentation into the file. Tested it locally
before committing and it produced invalid YAML, so it uses `printf` instead. Verified the file
is live at the Pages URL and parses with the correct ID (the first fetch 404'd purely because
the Pages build had not finished).

Released as 0.7.2.

## 2026-11-03 — validation after 19 days unattended

Validated the dev-cluster deployment after it had been running **19.4 days with zero restarts**
across all six pods, on the principle that consistency checks alone are not evidence (they all
passed in v0.3.x while the counting was 2x wrong).

Re-ran the only test that can fail honestly: injected exactly 1 GiB between pods in different
AZs and compared. ZoneTax reported 1.0814 GB, **+0.71%**, attributed to the correct zone pair
with both endpoints resolved to real pod names and counted once.

The control was made stricter than the v0.7.0 one. Previously both pods sat on a single node; this
time they were on two *different* nodes in the same zone, so the traffic crossed a host boundary
without crossing a zone boundary — the case a naive implementation miscounts. It produced **zero**
cross-AZ entries.

Supporting live checks, all passing: coverage 5/5 with `complete: true`; entry sums equal to
totals within float precision (2.2e-16) and all 74 entries exact on `gb * 0.02`; **169/169**
contiguous hourly buckets with no negatives and no spikes (max/mean 1.5x); `/metrics` route count
equal to API entries (74 = 74) with the series sum matching the total; reported zones matching
`topology.kubernetes.io/zone` on every node with 0 entries where `src_zone == dst_zone`; all 4
node-level fallback endpoints naming real nodes in the right zone; counters advancing live; and
zero error or panic lines in 7 days of logs across all five agents and the collector.

Compared against the AWS bill for 2026-11-02, scoped to the cluster's own 5 instances: AWS billed
15.352 GB = 7.676 GB unique at $0.1535, ZoneTax reported 4.060 GB at $0.0812, i.e. **-47.1%**.
Confirmed both sides were comparable first — all 24 hourly buckets present and none flagged
incomplete, all 5 instances present in the resource-level bill, and 8 non-cluster resources in
the account that also billed inter-AZ transfer excluded (which is why the account-wide 20.2 GB
figure must not be used). Coverage is *better* than the -68% seen on 2026-10-16, so the trend is
not a regression, and the error direction remains under-reporting, which is the safe direction.

Two reporting mistakes of mine worth noting, both caught before they became claims: I first
looked for `zonetax_route_cross_az_cost_usd_per_hour` and reported 0 route series, which looked
like a regression but was the wrong metric name; and I read `unattributed_gb` off history buckets
where that field does not exist, getting a misleading 0.0000 from a `.get()` default.

Test pods and service deleted, port-forward closed, namespace confirmed back to the 6 expected
pods. Recorded in `docs/accuracy.md`.

## 2026-11-07: Interactive architecture map

Published an interactive architecture map (generated with Floorplan, github.com/haydenschmitty/floorplan)
at https://gargkrishna730.github.io/zonetax/architecture/ and linked it from the README "How it works"
section. It lives on the `gh-pages` branch at `architecture/index.html`; the release workflow only
rewrites its own files there, so releases don't remove it. The local `floorplan/` folder is
self-gitignored. To refresh after code changes: ask Claude Code to "update the floorplan", then
`node floorplan/serve.mjs --export <file> --include flows,notes` and copy the file to
`gh-pages:architecture/index.html`.

## 2026-12-11 — collector OOMKill found, fixed, and dev deployment retired

Went to tear ZoneTax down from the test cluster and checked health first. The collector had
**83 restarts**, `OOMKilled`, roughly every 15 minutes — while still reporting correct data and
`coverage.complete: true`. That is why four validation runs missed it: the failure mode was
restarts and history gaps, not wrong numbers.

The first diagnosis was wrong, and worth recording as such. `GOMEMLIMIT` was set to
`limits.memory` exactly; since it is a soft target the runtime may exceed, aiming it at the hard
cgroup cap makes ordinary GC overshoot fatal. Fixed it to 80% of the limit, deployed, and **the
OOM continued**. The measurement disproved the hypothesis: steady state was ~186Mi, below both
the old and new `GOMEMLIMIT`, so the GC target was never the binding constraint.

The real cause was sizing. The collector holds the live route table plus 7 days of history, so its
footprint tracks node count and route cardinality rather than traffic volume. 256Mi was chosen
back when the cluster had 5 nodes and ~40 routes; during this session it autoscaled 5 -> 7 -> 5
and route count reached ~112. Raising the limit to 512Mi gave **0 restarts over 21 minutes**, with ~260Mi
typical and periodic peaks to **325Mi** — 27% above the old 256Mi cap, which closes the argument.

The peak only appeared once the pod had been up ~25 minutes. An earlier spot check at +7m read
267Mi and was written up as "stable", which understated it; the longer watch corrected that and
also showed 325Mi is 63% of the new 512Mi limit, so the default is sized for small-to-medium
clusters rather than the "few hundred routes" first claimed.

Shipped both changes, since 256Mi was the chart default every user inherited: `goMemLimitPercent`
(default 80, with a helper handling Mi/Gi/M/G and leaving `GOMEMLIMIT` unset when no limit is
set), limits 256Mi -> 512Mi, requests 128Mi -> 192Mi, plus README and values.yaml sizing guidance.

An earlier false alarm the same day: `jsonpath` printed `GOMEMLIMIT=` and looked like an unset
variable. It was a reporting artifact — `valueFrom` entries have no `.value` field, and
`kubectl describe` showed the value resolving correctly.

Then removed the deployment from the test cluster as requested. A final API snapshot (costs,
history, top, map, metrics) was taken first, since the history PVC was 69 days old and not
recoverable once deleted.

Teardown is complete and verified: Helm release uninstalled, then the retained PVC (Helm keeps it
via `helm.sh/resource-policy: keep`) and the namespace deleted. Confirmed zero remaining
namespaces, ClusterRoles, ClusterRoleBindings, PVs, PriorityClasses or pods matching zonetax, all
five nodes still `Ready`, and the backing EBS volume gone rather than merely detached
(`describe-volumes` returns `InvalidVolume.NotFound`, and a tag-filtered search returns nothing),
so it is no longer billing.

One scope note on the fix: 512Mi was validated on 5 nodes with ~92 routes, because the cluster
had already scaled back down by then. The OOM itself happened at 7 nodes with ~112 routes, so the
fix was never run against the exact workload that broke it. Assuming memory scales linearly with
route count — pessimistic, since the 7-day history window is bounded regardless — 112 routes
projects to ~396Mi, which is 77% of 512Mi and 155% of the old 256Mi. The fix holds on that
arithmetic, but the last stretch is projection rather than measurement.

### 2026-12-19: silent $0 when kernel byte accounting is off

Found by a design review: with `net.netfilter.nf_conntrack_acct=0` every conntrack flow carries
-1 bytes, the aggregator only adds values above 0, and the node looked like it sent no cross-AZ
traffic. `Flow.HasByteAccounting()` existed but only tests called it. The Helm init container
normally sets the sysctl, so this only bites when that step fails or is disabled, but the
failure was silent, which breaks rule 1.

- **Agent** reads the sysctl at startup and every sample (authoritative under hostNetwork),
  falling back to `HasByteAccounting()` on flows when it can't be read. Flows alone mislead
  both ways: connections opened before the sysctl was set never get counters, and ones opened
  before it was turned off keep theirs. New metrics: `zonetax_agent_byte_accounting_enabled`
  (1/0/-1 not yet known) and `zonetax_agent_flows_without_bytes_total`.
- **Collector**: an agent reporting 0 lands in `coverage.nodes_without_byte_accounting`, makes
  `zonetax_coverage_complete` 0 and does not count as measured.
- **API/UI/CLI**: `/api/v1/map` gains `nodes_without_byte_accounting` and `cost_unknown`. UI shows
  a warning naming the nodes and the fix, "unknown" instead of $0 when nothing is measured, and
  a "partial, N nodes not measured" tag when some are. CLI `top`/`report` match.

Rejected during review: marking a history gap every cycle while any node is off. It would hide
the healthy nodes' history and stop 5-minute downsampling (compaction keeps gap snapshots),
reintroducing the collector memory growth fixed on 2026-10-03.

Known limits: coverage is current, not stored per history snapshot, so a past custom window
recorded while accounting was off still reads $0, and the hourly history chart has no unknown
state. Not verified live: the test cluster is torn down, so no axe run or Playwright screenshot
(rules 3 and 11); covered by Go and Vitest unit tests only.

ECC `go-review` pass on the same change (0 critical, 0 high): collector now publishes the cost
gauges as NaN (not 0) when no agent can count bytes, plus `zonetax_nodes_without_byte_accounting`;
the agent's no-bytes counter only counts flows it owns and resolved (cross-node flows appear in
both nodes' tables); `top` no longer says "no traffic" when some nodes are unmeasured.
