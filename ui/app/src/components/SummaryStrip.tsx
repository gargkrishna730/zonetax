import type { MapSummary } from '../mapSummary'
import type { MapRange } from '../types'
import { fmtGB, fmtUSD } from '../format'
import { RANGE_LABEL } from '../labels'

export interface SummaryStripProps {
  summary: MapSummary
  range: MapRange
  partial: boolean
  observedHours: number | null
  crossAZTrafficPercent: number | null
  unattributedGB?: number
  // No node can count bytes: totals measure nothing, so show "unknown" instead of $0.
  costUnknown?: boolean
  // Nodes that can't count bytes: totals are real but low, so they are tagged partial.
  unmeasuredNodeCount?: number
}

const RANGE_DAYS: Partial<Record<MapRange, number>> = { '1h': 1 / 24, '6h': 0.25, '24h': 1, '7d': 7 }

/** Four headline KPIs. Each states its window; partial windows are flagged in words, and the
 * daily run-rate is only shown when it can be computed honestly from observed time. */
export function SummaryStrip({ summary, range, partial, observedHours, crossAZTrafficPercent, unattributedGB, costUnknown, unmeasuredNodeCount = 0 }: SummaryStripProps) {
  const label = RANGE_LABEL[range]
  const days = RANGE_DAYS[range]
  const hours = partial ? observedHours : days ? days * 24 : null
  const perDay = !costUnknown && hours && hours >= 1 ? (summary.totalCostUSD / hours) * 24 : null
  const top = summary.highestCostRoute
  const topShare = top && summary.totalCostUSD > 0 ? (100 * top.cost_usd) / summary.totalCostUSD : null

  return (
    <section className="kpi-row" aria-label="Summary">
      <div className="card kpi">
        <span className="kpi-label">Cross-AZ spend</span>
        <span className="kpi-value">{costUnknown ? 'unknown' : fmtUSD(summary.totalCostUSD)}</span>
        <span className="kpi-sub">
          {label}
          {partial && <span className="partial-tag"> · partial window</span>}
          {!costUnknown && unmeasuredNodeCount > 0 && (
            <span className="partial-tag"> · partial, {unmeasuredNodeCount} node{unmeasuredNodeCount === 1 ? '' : 's'} not measured</span>
          )}
        </span>
      </div>
      <div className="card kpi">
        <span className="kpi-label">Projected per day</span>
        <span className="kpi-value">{perDay !== null ? fmtUSD(perDay) : costUnknown ? 'unknown' : '—'}</span>
        <span className="kpi-sub">
          {costUnknown
            ? 'no node can count bytes'
            : perDay !== null
            ? `${fmtUSD(perDay * 30)} / month at this rate${partial && hours ? `, from ${hours.toFixed(1)} h observed` : ''}`
            : 'needs at least 1 hour of observed data'}
        </span>
      </div>
      <div className="card kpi">
        <span className="kpi-label">Cross-AZ traffic</span>
        <span className="kpi-value">{fmtGB(summary.totalGB)}</span>
        <span className="kpi-sub">
          {summary.routeCount} zone route{summary.routeCount === 1 ? '' : 's'} · {summary.affectedWorkloadCount} workloads
          {crossAZTrafficPercent !== null && ` · ${crossAZTrafficPercent.toFixed(0)}% of all traffic`}
        </span>
        {unattributedGB !== undefined && unattributedGB > 0 && (
          <span className="kpi-sub" title="Traffic with an endpoint outside the cluster (internet, managed databases, load balancers). ZoneTax cannot tell which side crossed an AZ, so it is not costed here, but your cloud bill may include part of it.">
            + {fmtGB(unattributedGB)} outside the cluster, not costed
          </span>
        )}
      </div>
      <div className="card kpi">
        <span className="kpi-label">Top cost driver</span>
        <span className="kpi-value small" title={top ? `${top.src_namespace}/${top.src_workload} → ${top.dst_namespace}/${top.dst_workload}` : undefined}>
          {top ? `${top.src_workload} → ${top.dst_workload}` : '—'}
        </span>
        <span className="kpi-sub">
          {top ? `${fmtUSD(top.cost_usd)}${topShare !== null ? ` · ${topShare.toFixed(0)}% of spend` : ''} · ${top.src_zone} → ${top.dst_zone}` : costUnknown ? 'unknown' : 'no cross-AZ traffic'}
        </span>
      </div>
    </section>
  )
}
