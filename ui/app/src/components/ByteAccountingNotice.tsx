export interface ByteAccountingNoticeProps {
  nodes?: string[]
  costUnknown?: boolean
}

/** Warns when some or all nodes cannot count bytes, so missing traffic never reads as $0. */
export function ByteAccountingNotice({ nodes, costUnknown }: ByteAccountingNoticeProps) {
  if (!nodes || nodes.length === 0) return null
  return (
    <div className="notice notice-warning" role="status">
      <strong>{costUnknown ? 'Cost unknown.' : 'Some nodes are not measured.'}</strong>
      <span>
        Kernel byte accounting is off on {nodes.length} node{nodes.length === 1 ? '' : 's'}: {nodes.join(', ')}. Their
        traffic is not in these numbers (unknown, not $0). Fix on each node:{' '}
        <code>sysctl -w net.netfilter.nf_conntrack_acct=1</code>
      </span>
    </div>
  )
}
