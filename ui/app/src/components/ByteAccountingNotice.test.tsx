import '@testing-library/jest-dom/vitest'
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ByteAccountingNotice } from './ByteAccountingNotice'
import { SummaryStrip } from './SummaryStrip'
import { KpiPanel } from './KpiPanel'
import { computeMapSummary } from '../mapSummary'
import type { CostsResponse } from '../types'

describe('byte accounting off', () => {
  it('renders nothing when every node counts bytes', () => {
    const { container } = render(<ByteAccountingNotice nodes={[]} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('names the nodes and the fix', () => {
    render(<ByteAccountingNotice nodes={['n1', 'n2']} costUnknown />)
    expect(screen.getByRole('status')).toHaveTextContent('Cost unknown.')
    expect(screen.getByRole('status')).toHaveTextContent('2 nodes: n1, n2')
    expect(screen.getByText('sysctl -w net.netfilter.nf_conntrack_acct=1')).toBeInTheDocument()
  })

  it('says partial, not unknown, when only some nodes are affected', () => {
    render(<ByteAccountingNotice nodes={['n2']} />)
    expect(screen.getByRole('status')).toHaveTextContent('Some nodes are not measured.')
  })

  it('SummaryStrip shows unknown instead of $0', () => {
    render(
      <SummaryStrip summary={computeMapSummary([])} range="24h" partial={false} observedHours={null} crossAZTrafficPercent={null} costUnknown />,
    )
    expect(screen.getAllByText('unknown')).toHaveLength(3)
    expect(screen.queryByText('no cross-AZ traffic')).not.toBeInTheDocument()
    expect(screen.queryByText('$0.00')).not.toBeInTheDocument()
  })

  it('SummaryStrip tags real totals as partial when some nodes are not measured', () => {
    render(
      <SummaryStrip summary={computeMapSummary([])} range="24h" partial={false} observedHours={null} crossAZTrafficPercent={null} unmeasuredNodeCount={1} />,
    )
    expect(screen.getByText(/partial, 1 node not measured/)).toBeInTheDocument()
  })

  it('KpiPanel shows unknown when no measured node can count bytes', () => {
    const costs: CostsResponse = {
      server_time_utc: new Date().toISOString(),
      scrape_interval_seconds: 30,
      entries: [],
      totals: { cross_az_cost_usd: 0, cross_az_gb: 0, same_az_gb: 0, price_per_gb_usd: 0.02, price_per_gb_direction_usd: 0.01 },
      coverage: { nodes_total: 1, nodes_measured: 0, complete: false, nodes_without_byte_accounting: ['n1'] },
    }
    render(<KpiPanel costs={costs} fetchError={null} />)
    expect(screen.getByText('unknown')).toBeInTheDocument()
  })
})
