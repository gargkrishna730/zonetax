import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ReactFlow,
  ReactFlowProvider,
  Background,
  Controls,
  applyNodeChanges,
  useReactFlow,
  type Node,
  type NodeChange,
  type EdgeMarker,
  MarkerType,
} from '@xyflow/react'
import '@xyflow/react/dist/style.css'
import './dashboard.css'

import type { CostsResponse, HistoryRange, MapEntry, MapRange } from './types'
import { buildZoneFlow, buildWorkloadFlow, buildWorkloadPairBreakdown, srcWorkloadKey, dstWorkloadKey, type FlowGraph, type WorkloadPairBreakdown } from './flowGraph'
import { fmtDuration, fmtGB, fmtUSD } from './format'
import { nodeMatchesQuery, neighborhoodOf } from './mapSearch'
import { useHistory } from './useHistory'
import { useMapData } from './useMapData'
import {
  emptyFilters,
  applyFilters,
  buildFilterOptions,
  extractZones,
  extractNamespaces,
  extractWorkloads,
  extractSrcWorkloads,
  extractDstWorkloads,
  extractRoutes,
  type MapFilters,
} from './mapFilters'
import { applyMapMode, MAP_MODES, type MapMode } from './mapModes'
import { computeMapSummary } from './mapSummary'
import { costScale } from './theme'
import { dataStatusOf } from './labels'
import { Segmented } from './components/Segmented'
import { FlowBoxNode, type FlowBoxNodeData } from './components/FlowBoxNode'
import { FlowGraphEdge, type FlowGraphEdgeData } from './components/FlowGraphEdge'
import { EdgeDrillDownPanel, type DrillDownSelection } from './components/EdgeDrillDownPanel'
import { MapLegend } from './components/MapLegend'
import { KpiPanel } from './components/KpiPanel'
import { useTheme } from './useTheme'
import { CostHistoryChart } from './components/CostHistoryChart'
import { Toolbar } from './components/Toolbar'
import { FilterPanel, type FilterGroupDef, type RangeFilterDef, type ActiveChip } from './components/FilterPanel'
import { ByteAccountingNotice } from './components/ByteAccountingNotice'
import { SummaryStrip } from './components/SummaryStrip'
import { RouteDetailsPanel } from './components/RouteDetailsPanel'
import { TopOffendersTable } from './components/TopOffendersTable'

const POLL_MS = 10_000

const nodeTypes = { flowBox: FlowBoxNode }
const edgeTypes = { flowGraph: FlowGraphEdge }

type ViewMode = 'zone' | 'workload'

/** ReactFlow's `fitView` prop only runs once, on the component's initial mount — switching
 * viewMode later re-renders with all-new nodes/edges but does NOT re-run fitView, so the
 * viewport stays framed for whichever view was active first. Caught this via a real headless
 * browser screenshot against live 15-workload data: switching to the workload view left most
 * boxes rendered off-canvas, framed for the much smaller zone view instead. Fixed by calling
 * fitView() imperatively (via useReactFlow, which requires living inside a ReactFlowProvider)
 * whenever viewMode or the node count changes. */
function RefitOnViewChange({ viewMode, nodeCount }: { viewMode: ViewMode; nodeCount: number }) {
  const { fitView } = useReactFlow()
  useEffect(() => {
    const id = requestAnimationFrame(() => fitView({ padding: 0.15, duration: 200 }))
    return () => cancelAnimationFrame(id)
  }, [viewMode, nodeCount, fitView])
  return null
}

/** Nodes are laid out on a static, deterministic circle (or side-by-side row for <=2 nodes) —
 * no force simulation. See flowGraph.ts's doc for the original rationale; unchanged here. */
function initialNodePosition(index: number, total: number): { x: number; y: number } {
  const boxWidth = 190
  if (total <= 2) {
    const width = 900
    const x = total === 1 ? width / 2 : index === 0 ? width * 0.25 : width * 0.75
    return { x, y: 260 }
  }
  const r = Math.max(230, (total * boxWidth * 1.15) / (2 * Math.PI))
  const cx = r + 160
  const cy = r + 120
  const angle = -Math.PI / 2 + index * ((2 * Math.PI) / total)
  return { x: cx + r * Math.cos(angle), y: cy + r * Math.sin(angle) }
}

/** Left-to-right layered layout for the workload view: pure senders on the left, nodes that both
 * send and receive in the middle, pure receivers on the right, each column sorted by cost. Reads
 * as a flow and stays legible with many workloads (a circle shrinks everything to fit). */
function layeredPositions(graph: FlowGraph): Map<string, { x: number; y: number }> {
  const out = new Map<string, number>()
  const inn = new Map<string, number>()
  for (const p of graph.pairs) {
    out.set(p.srcId, (out.get(p.srcId) ?? 0) + p.cost)
    inn.set(p.dstId, (inn.get(p.dstId) ?? 0) + p.cost)
  }
  const cols: string[][] = [[], [], []]
  for (const n of graph.nodes) {
    const o = out.has(n.id), i = inn.has(n.id)
    cols[o && !i ? 0 : o && i ? 1 : 2].push(n.id)
  }
  const weight = (id: string) => (out.get(id) ?? 0) + (inn.get(id) ?? 0)
  // Long columns wrap into side-by-side sub-columns so the map stays wide rather than tall
  // (a tall map forces fitView to zoom out until labels are unreadable).
  const MAX_ROWS = 7
  const rowGap = 78
  const subGap = 240
  const groupGap = 380
  const pos = new Map<string, { x: number; y: number }>()
  const used = cols.filter((c) => c.length > 0)
  const rowsIn = (c: string[]) => Math.min(MAX_ROWS, c.length)
  const maxRows = Math.max(...used.map(rowsIn))
  let x = 0
  for (const col of used) {
    col.sort((a, b) => weight(b) - weight(a))
    const subCols = Math.ceil(col.length / MAX_ROWS)
    col.forEach((id, k) => {
      const sc = Math.floor(k / MAX_ROWS)
      const inSub = Math.min(MAX_ROWS, col.length - sc * MAX_ROWS)
      const top = ((maxRows - inSub) * rowGap) / 2
      pos.set(id, { x: x + sc * subGap, y: top + (k % MAX_ROWS) * rowGap })
    })
    x += (subCols - 1) * subGap + groupGap
  }
  return pos
}

async function fetchCosts(): Promise<CostsResponse> {
  const res = await fetch('/api/v1/costs', { cache: 'no-store' })
  if (!res.ok) throw new Error(`/api/v1/costs: HTTP ${res.status}`)
  return res.json()
}

export default function App() {
  // Legacy /api/v1/costs poll — still backs the collector-session KpiPanel/CostHistoryChart
  // section retained below the Service Map (cumulative "this session" metrics remain useful
  // alongside the new time-windowed map, and neither replaces the other).
  const [costs, setCosts] = useState<CostsResponse | null>(null)
  const [fetchError, setFetchError] = useState<string | null>(null)
  const [historyRange, setHistoryRange] = useState<HistoryRange>('24h')
  const history = useHistory(historyRange)

  // --- Cross-AZ Service Map state ---------------------------------------------------------
  const [mapRange, setMapRange] = useState<MapRange>('24h')
  const [customSince, setCustomSince] = useState<string | null>(null)
  const [customUntil, setCustomUntil] = useState<string | null>(null)
  const [autoRefresh, setAutoRefresh] = useState(true)
  const mapData = useMapData(mapRange, customSince, customUntil, autoRefresh ? 15_000 : 0x7fffffff)
  const [filters, setFilters] = useState<MapFilters>(emptyFilters())
  const [mapMode, setMapMode] = useState<MapMode>('all')
  const [maxConnections, setMaxConnections] = useState<number>(50)
  const [viewMode, setViewMode] = useState<ViewMode>('zone')
  const [selectedRoute, setSelectedRoute] = useState<MapEntry | null>(null)
  const [offendersCollapsed, setOffendersCollapsed] = useState(false)
  const [pairFilter, setPairFilter] = useState<{ srcKey: string; dstKey: string; srcLabel: string; dstLabel: string } | null>(null)
  const [drillDown, setDrillDown] = useState<DrillDownSelection | null>(null)
  const [mapFullscreen, setMapFullscreen] = useState(false)
  const [mapSearch, setMapSearch] = useState('')
  const [focusedNodeId, setFocusedNodeId] = useState<string | null>(null)
  const nodePositionsRef = useRef<Map<string, { x: number; y: number }>>(new Map())
  const [theme, setTheme] = useTheme()
  const [filtersOpen, setFiltersOpen] = useState(() => typeof window === 'undefined' || window.innerWidth > 900)

  useEffect(() => {
    let cancelled = false
    async function poll() {
      try {
        const data = await fetchCosts()
        if (!cancelled) {
          setCosts(data)
          setFetchError(null)
        }
      } catch (err) {
        if (!cancelled) setFetchError(err instanceof Error ? err.message : String(err))
      }
    }
    poll()
    const id = setInterval(poll, POLL_MS)
    return () => {
      cancelled = true
      clearInterval(id)
    }
  }, [])

  // The topbar and timebar are both sticky; the filter sidebar must sit below them. Their height
  // changes with wrapping (narrow windows, long cloud/region names), so measure instead of
  // hard-coding: a wrong guess left the sidebar overlapping the content (caught in a screenshot).
  useEffect(() => {
    const topbar = document.querySelector('.topbar') as HTMLElement | null
    const timebar = document.querySelector('.timebar') as HTMLElement | null
    if (!topbar || !timebar) return
    const apply = () => {
      document.documentElement.style.setProperty('--topbar-h', `${Math.round(topbar.offsetHeight)}px`)
      document.documentElement.style.setProperty('--header-h', `${Math.round(topbar.offsetHeight + timebar.offsetHeight)}px`)
    }
    apply()
    const ro = new ResizeObserver(apply)
    ro.observe(topbar)
    ro.observe(timebar)
    return () => ro.disconnect()
  }, [])

  useEffect(() => {
    if (!mapFullscreen) return
    function onKey(e: KeyboardEvent) {
      if (e.key === 'Escape') setMapFullscreen(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [mapFullscreen])

  const allEntries: MapEntry[] = useMemo(() => mapData.data?.entries ?? [], [mapData.data])

  // Filters are applied BEFORE the map mode/cap — filtering must never be silently overridden
  // by "top N" truncation, and mode/cap operate on whatever the user has already scoped to.
  const filteredEntries = useMemo(() => applyFilters(allEntries, filters), [allEntries, filters])
  const pairScopedEntries = useMemo(
    () =>
      pairFilter
        ? filteredEntries.filter((e) => srcWorkloadKey(e) === pairFilter.srcKey && dstWorkloadKey(e) === pairFilter.dstKey)
        : filteredEntries,
    [filteredEntries, pairFilter],
  )
  const { shown: modeShownEntries, hiddenCount, totalRoutes } = useMemo(
    () =>
      applyMapMode(
        pairScopedEntries,
        mapMode,
        maxConnections,
        // Route granularity must match what's actually drawn for the ACTIVE view — zone-pair in
        // Zone->Zone, workload-pair in Workload->Workload. See mapModes.ts's doc for the real
        // bug this fixes: capping was always keyed by zone-pair, silently leaving the Workload
        // view's much larger route count completely uncapped.
        viewMode === 'zone' ? (e) => e.src_zone + '>' + e.dst_zone : (e) => srcWorkloadKey(e) + '>' + dstWorkloadKey(e),
      ),
    [pairScopedEntries, mapMode, maxConnections, viewMode],
  )

  const summary = useMemo(() => computeMapSummary(filteredEntries), [filteredEntries])
  const crossAZTrafficPercent =
    costs?.totals && costs.totals.cross_az_gb + costs.totals.same_az_gb > 0
      ? (100 * costs.totals.cross_az_gb) / (costs.totals.cross_az_gb + costs.totals.same_az_gb)
      : null

  // --- Filter panel option groups (counts reflect the CURRENT filtered set, honestly live) ---
  const zoneOptions = useMemo(() => buildFilterOptions(allEntries, extractZones, (v) => v), [allEntries])
  const namespaceOptions = useMemo(() => buildFilterOptions(allEntries, extractNamespaces, (v) => v), [allEntries])
  const workloadLabelOf = useCallback(
    (key: string) => {
      const found = allEntries.find((e) => srcWorkloadKey(e) === key || dstWorkloadKey(e) === key)
      if (!found) return key
      return srcWorkloadKey(found) === key ? found.src_workload : found.dst_workload
    },
    [allEntries],
  )
  const workloadOptions = useMemo(() => buildFilterOptions(allEntries, extractWorkloads, workloadLabelOf), [allEntries, workloadLabelOf])
  const srcWorkloadOptions = useMemo(() => buildFilterOptions(allEntries, extractSrcWorkloads, workloadLabelOf), [allEntries, workloadLabelOf])
  const dstWorkloadOptions = useMemo(() => buildFilterOptions(allEntries, extractDstWorkloads, workloadLabelOf), [allEntries, workloadLabelOf])
  const routeOptions = useMemo(() => buildFilterOptions(allEntries, extractRoutes, (v) => v.replace('>', ' → ')), [allEntries])

  function toggleInSet(setKey: keyof MapFilters, value: string) {
    setFilters((f) => {
      const next = { ...f, [setKey]: new Set(f[setKey] as Set<string>) } as MapFilters
      const s = next[setKey] as Set<string>
      if (s.has(value)) s.delete(value)
      else s.add(value)
      return next
    })
  }
  function selectAllIn(setKey: keyof MapFilters, values: string[]) {
    setFilters((f) => ({ ...f, [setKey]: new Set(values) }))
  }
  function clearSet(setKey: keyof MapFilters) {
    setFilters((f) => ({ ...f, [setKey]: new Set() }))
  }

  const filterGroups: FilterGroupDef[] = [
    { key: 'zones', title: 'Availability zone', options: zoneOptions, selected: filters.zones, onToggle: (v) => toggleInSet('zones', v), onSelectAll: () => selectAllIn('zones', zoneOptions.map((o) => o.value)), onClearGroup: () => clearSet('zones'), searchable: true },
    { key: 'namespaces', title: 'Namespace', options: namespaceOptions, selected: filters.namespaces, onToggle: (v) => toggleInSet('namespaces', v), onSelectAll: () => selectAllIn('namespaces', namespaceOptions.map((o) => o.value)), onClearGroup: () => clearSet('namespaces'), searchable: true },
    { key: 'workloads', title: 'Workload', options: workloadOptions, selected: filters.workloads, onToggle: (v) => toggleInSet('workloads', v), onSelectAll: () => selectAllIn('workloads', workloadOptions.map((o) => o.value)), onClearGroup: () => clearSet('workloads'), searchable: true },
  ]
  const advancedFilterGroups: FilterGroupDef[] = [
    { key: 'srcWorkloads', title: 'Source workload', options: srcWorkloadOptions, selected: filters.srcWorkloads, onToggle: (v) => toggleInSet('srcWorkloads', v), onSelectAll: () => selectAllIn('srcWorkloads', srcWorkloadOptions.map((o) => o.value)), onClearGroup: () => clearSet('srcWorkloads'), searchable: true },
    { key: 'dstWorkloads', title: 'Destination workload', options: dstWorkloadOptions, selected: filters.dstWorkloads, onToggle: (v) => toggleInSet('dstWorkloads', v), onSelectAll: () => selectAllIn('dstWorkloads', dstWorkloadOptions.map((o) => o.value)), onClearGroup: () => clearSet('dstWorkloads'), searchable: true },
    { key: 'routes', title: 'Cross-AZ route', options: routeOptions, selected: filters.routes, onToggle: (v) => toggleInSet('routes', v), onSelectAll: () => selectAllIn('routes', routeOptions.map((o) => o.value)), onClearGroup: () => clearSet('routes'), searchable: true },
  ]
  const rangeFilters: RangeFilterDef[] = [
    { key: 'cost', title: 'Route cost', min: filters.costMin, max: filters.costMax, onMinChange: (v) => setFilters((f) => ({ ...f, costMin: v })), onMaxChange: (v) => setFilters((f) => ({ ...f, costMax: v })), unit: 'USD', presets: [{ label: '≥ $0.01', min: 0.01 }, { label: '≥ $0.10', min: 0.1 }, { label: '≥ $1', min: 1 }] },
    { key: 'traffic', title: 'Route traffic', min: filters.trafficMinGB, max: filters.trafficMaxGB, onMinChange: (v) => setFilters((f) => ({ ...f, trafficMinGB: v })), onMaxChange: (v) => setFilters((f) => ({ ...f, trafficMaxGB: v })), unit: 'GB', step: 0.1, presets: [{ label: '≥ 1 GB', min: 1 }, { label: '≥ 10 GB', min: 10 }] },
  ]
  const activeChips: ActiveChip[] = useMemo(() => {
    const chips: ActiveChip[] = []
    const addAll = (values: Set<string>, key: string, labelOf: (v: string) => string, clear: (v: string) => void) => {
      for (const v of values) chips.push({ key: key + ':' + v, label: `${key}: ${labelOf(v)}`, onRemove: () => clear(v) })
    }
    addAll(filters.zones, 'AZ', (v) => v, (v) => toggleInSet('zones', v))
    addAll(filters.namespaces, 'ns', (v) => v, (v) => toggleInSet('namespaces', v))
    addAll(filters.workloads, 'workload', workloadLabelOf, (v) => toggleInSet('workloads', v))
    addAll(filters.srcWorkloads, 'src', workloadLabelOf, (v) => toggleInSet('srcWorkloads', v))
    addAll(filters.dstWorkloads, 'dst', workloadLabelOf, (v) => toggleInSet('dstWorkloads', v))
    addAll(filters.routes, 'route', (v) => v.replace('>', '→'), (v) => toggleInSet('routes', v))
    if (filters.costMin !== null && filters.costMin > 0) chips.push({ key: 'costMin', label: `cost ≥ $${filters.costMin}`, onRemove: () => setFilters((f) => ({ ...f, costMin: null })) })
    if (filters.costMax !== null && filters.costMax > 0) chips.push({ key: 'costMax', label: `cost ≤ $${filters.costMax}`, onRemove: () => setFilters((f) => ({ ...f, costMax: null })) })
    if (filters.trafficMinGB !== null && filters.trafficMinGB > 0) chips.push({ key: 'trafficMin', label: `traffic ≥ ${filters.trafficMinGB}GB`, onRemove: () => setFilters((f) => ({ ...f, trafficMinGB: null })) })
    if (filters.trafficMaxGB !== null && filters.trafficMaxGB > 0) chips.push({ key: 'trafficMax', label: `traffic ≤ ${filters.trafficMaxGB}GB`, onRemove: () => setFilters((f) => ({ ...f, trafficMaxGB: null })) })
    return chips
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filters, workloadLabelOf])

  // --- Map graph (reuses flowGraph.ts's existing aggregation — MapEntry is structurally
  // identical to CostEntry, so buildZoneFlow/buildWorkloadFlow apply unchanged, satisfying the
  // "reuse existing calculations, don't recompute in the UI" constraint). ---------------------
  const flowGraph: FlowGraph = useMemo(
    () => (viewMode === 'zone' ? buildZoneFlow(modeShownEntries) : buildWorkloadFlow(modeShownEntries)),
    [modeShownEntries, viewMode],
  )

  const [nodes, setNodes] = useState<Node<FlowBoxNodeData, 'flowBox'>[]>([])
  useEffect(() => {
    const layered = viewMode === 'workload' ? layeredPositions(flowGraph) : null
    setNodes((prev) => {
      const prevById = new Map(prev.map((n) => [n.id, n]))
      return flowGraph.nodes.map((n, i) => {
        const posKey = viewMode + ':' + n.id
        const existingNode = prevById.get(n.id)
        const existingPos = nodePositionsRef.current.get(posKey)
        const position = existingNode?.position ?? existingPos ?? layered?.get(n.id) ?? initialNodePosition(i, flowGraph.nodes.length)
        nodePositionsRef.current.set(posKey, position)
        return { id: n.id, type: 'flowBox' as const, position, ariaLabel: `${n.label}${n.sublabel ? ', ' + n.sublabel : ''}. Press Enter to focus its routes.`, data: viewMode === 'workload' ? { label: n.label, namespace: n.sublabel } : { label: n.label, sublabel: n.sublabel } }
      })
    })
  }, [flowGraph, viewMode])

  const onNodesChange = useCallback((changes: NodeChange<Node<FlowBoxNodeData, 'flowBox'>>[]) => {
    setNodes((nds) => applyNodeChanges(changes, nds))
  }, [])

  useEffect(() => {
    setFocusedNodeId(null)
  }, [viewMode, pairFilter, mapMode])

  const nodesById = useMemo(() => new Map(flowGraph.nodes.map((n) => [n.id, n])), [flowGraph.nodes])
  const focusedNeighborhood = useMemo(
    () => (focusedNodeId ? neighborhoodOf(focusedNodeId, flowGraph.pairs) : null),
    [focusedNodeId, flowGraph.pairs],
  )
  const isNodeDimmed = useCallback(
    (id: string) => {
      const node = nodesById.get(id)
      if (mapSearch.trim() && (!node || !nodeMatchesQuery(node, mapSearch))) return true
      if (focusedNeighborhood && !focusedNeighborhood.has(id)) return true
      return false
    },
    [nodesById, mapSearch, focusedNeighborhood],
  )

  const maxPairCostForRamp = flowGraph.maxPairCost || 1
  const maxPairGbForWidth = Math.max(1e-9, ...flowGraph.pairs.map((p) => p.gb))
  const edges = useMemo(() => {
    const breakdownHeading = viewMode === 'zone' ? 'Top workloads' : 'Top zone routes'
    return flowGraph.pairs.map((pair) => {
      const isSelected = selectedRoute && viewMode === 'zone' && pair.srcId === selectedRoute.src_zone && pair.dstId === selectedRoute.dst_zone
      const color = mapData.error ? 'var(--text-muted)' : costScale(pair.cost / maxPairCostForRamp)
      const partial = !!mapData.data && !mapData.data.complete
      const widthPx = Math.max(1.5, Math.min(8, 1.5 + 6.5 * Math.sqrt(pair.gb / maxPairGbForWidth)))
      // userSpaceOnUse keeps arrowheads a fixed size instead of scaling with stroke width.
      const marker: EdgeMarker = { type: MarkerType.ArrowClosed, color, width: 16, height: 16, markerUnits: 'userSpaceOnUse' }
      const srcNode = flowGraph.nodes.find((n) => n.id === pair.srcId)
      const dstNode = flowGraph.nodes.find((n) => n.id === pair.dstId)
      // Zone view: clicking a route opens the drill-down panel (richer — a single zone-pair can
      // span many real workload pairs, and the panel is a full sortable/clickable list, not just
      // a route-details snapshot). Workload view: a route IS already the most granular thing, so
      // clicking it opens RouteDetailsPanel directly instead. These are deliberately mutually
      // exclusive per click — a real bug, caught via a live screenshot, had both panels able to
      // be open simultaneously in zone view, with RouteDetailsPanel's higher z-index silently
      // and completely hiding the drill-down panel underneath it, making the drill-down feature
      // unreachable by clicking a zone route. Also fixes a second issue found alongside it:
      // workload-view edges previously had NO click handler at all (onSelect was zone-view-only),
      // so clicking a route there did nothing.
      const onSelect =
        viewMode === 'zone'
          ? () => {
              setSelectedRoute(null)
              setDrillDown({
                srcLabel: srcNode?.label ?? pair.srcId,
                dstLabel: dstNode?.label ?? pair.dstId,
                totalCost: pair.cost,
                totalGb: pair.gb,
                pairs: buildWorkloadPairBreakdown(pair.entries),
              })
            }
          : () => {
              const first = pair.entries[0]
              if (first) {
                setDrillDown(null)
                setSelectedRoute(first)
              }
            }
      const dimmed = isNodeDimmed(pair.srcId) || isNodeDimmed(pair.dstId)
      // With many routes, only label ones carrying at least 2% of the most expensive route's cost.
      const compact = flowGraph.pairs.length > 12 && pair.cost < maxPairCostForRamp * 0.02
      return {
        id: `${pair.srcId}>${pair.dstId}`,
        source: pair.srcId,
        target: pair.dstId,
        type: 'flowGraph' as const,
        markerEnd: marker,
        focusable: false,
        data: { pair, color, widthPx, breakdownHeading, onSelect, dimmed, partial, compact, selected: !!isSelected || (drillDown?.srcLabel === (srcNode?.label ?? pair.srcId) && drillDown?.dstLabel === (dstNode?.label ?? pair.dstId)) } satisfies FlowGraphEdgeData,
      }
    })
  }, [flowGraph, viewMode, isNodeDimmed, selectedRoute, drillDown, mapData.error, mapData.data, maxPairCostForRamp, maxPairGbForWidth])

  const displayNodes = useMemo(
    () =>
      nodes.map((n) => ({
        ...n,
        data: {
          ...n.data,
          emphasis: focusedNodeId === n.id ? ('focused' as const) : isNodeDimmed(n.id) ? ('dimmed' as const) : undefined,
          onClick: () => setFocusedNodeId((cur) => (cur === n.id ? null : n.id)),
        },
      })),
    [nodes, focusedNodeId, isNodeDimmed],
  )

  const closeDrillDown = useCallback(() => setDrillDown(null), [])
  const closeRouteDetails = useCallback(() => setSelectedRoute(null), [])

  const dataStatus: 'loading' | 'error' | 'no-data' | 'no-match' | 'ok' = mapData.error
    ? 'error'
    : mapData.loading && !mapData.data
      ? 'loading'
      : !mapData.data?.has_data
        ? 'no-data'
        : filteredEntries.length === 0 && allEntries.length > 0
          ? 'no-match'
          : 'ok'

  const status = dataStatusOf(mapData.data, mapData.loading, mapData.error)
  const windowHours = useMemo(() => {
    const d = mapData.data
    if (!d) return null
    return (new Date(d.range_end_utc).getTime() - new Date(d.range_start_utc).getTime()) / 3600_000
  }, [mapData.data])
  const observedHours = useMemo(() => {
    const d = mapData.data
    // Unknown until history has loaded: never fall back to the full window length.
    if (!d || !history.data?.history_start_utc) return null
    const start = Math.max(new Date(d.range_start_utc).getTime(), new Date(history.data.history_start_utc).getTime())
    return Math.max(0, (new Date(d.range_end_utc).getTime() - start) / 3600_000)
  }, [mapData.data, history.data])
  const VIEW_OPTIONS = [
    { value: 'zone' as const, label: 'Zones', title: 'Zone to zone' },
    { value: 'workload' as const, label: 'Workloads', title: 'Workload to workload' },
  ]

  return (
    <div className="app" data-theme={theme}>
      <a className="skip-link" href="#main">Skip to content</a>
      <Toolbar
        cloud={mapData.data?.cloud || costs?.cloud}
        region={mapData.data?.region || costs?.region}
        range={mapRange}
        onRangeChange={setMapRange}
        customSince={customSince}
        customUntil={customUntil}
        onCustomRangeChange={(s, u) => {
          setCustomSince(s)
          setCustomUntil(u)
        }}
        data={mapData.data}
        loading={mapData.loading}
        error={mapData.error}
        autoRefresh={autoRefresh}
        onAutoRefreshChange={setAutoRefresh}
        onRefreshNow={mapData.refetch}
        theme={theme}
        onThemeChange={setTheme}
        filtersOpen={filtersOpen}
        onToggleFilters={() => setFiltersOpen((v) => !v)}
        activeFilterCount={activeChips.length}
      />

      <div className={`layout${filtersOpen ? '' : ' filters-hidden'}`}>
        {filtersOpen && (
          <FilterPanel
            groups={filterGroups}
            advancedGroups={advancedFilterGroups}
            ranges={rangeFilters}
            activeChips={activeChips}
            onResetAll={() => setFilters(emptyFilters())}
            maxConnections={maxConnections}
            onMaxConnectionsChange={setMaxConnections}
            hiddenRouteCount={hiddenCount}
            totalRouteCount={totalRoutes}
            onClose={() => setFiltersOpen(false)}
          />
        )}

        <main className="content" id="main" tabIndex={-1}>
          {status === 'error' && (
            <div className="notice notice-error" role="alert">
              <strong>Can't reach the collector.</strong> {mapData.error}. Showing the last data received.
            </div>
          )}
          {status === 'incomplete' && (
            <div className="notice notice-warning">
              <strong>Partial window.</strong>
              <span>
                {windowHours !== null && mapData.data?.unobserved_seconds !== undefined && mapData.data.unobserved_seconds > 0
                  ? `The collector missed ${fmtDuration(mapData.data.unobserved_seconds)} of this ${fmtDuration(windowHours * 3600)} window (restart or gap).`
                  : `The collector observed ${observedHours !== null ? `${observedHours.toFixed(1)} h` : 'part'} of the selected window.`}{' '}
                Totals are real but cover less than the full period. Routes are drawn dashed.
              </span>
            </div>
          )}

          <ByteAccountingNotice nodes={mapData.data?.nodes_without_byte_accounting} costUnknown={mapData.data?.cost_unknown} />

          <SummaryStrip
            summary={summary}
            range={mapRange}
            partial={status === 'incomplete'}
            observedHours={observedHours}
            crossAZTrafficPercent={crossAZTrafficPercent}
            unattributedGB={costs?.totals.total_unattributed_gb}
            costUnknown={mapData.data?.cost_unknown}
            unmeasuredNodeCount={mapData.data?.nodes_without_byte_accounting?.length ?? 0}
          />

          <CostHistoryChart range={historyRange} onRangeChange={setHistoryRange} history={history.data} loading={history.loading} error={history.error} />

          <section className="card" aria-labelledby="map-title">
            <div className="card-head">
              <h2 id="map-title">Traffic map</h2>
              <span className="card-sub num">
                {flowGraph.nodes.length} {viewMode === 'zone' ? 'zones' : 'workloads'} · {flowGraph.pairs.length} routes · {mapData.data?.cost_unknown ? 'cost unknown' : `${fmtUSD(summary.totalCostUSD)} · ${fmtGB(summary.totalGB)}`}
              </span>
              <span className="spacer" />
              <div className="map-tools">
                <Segmented
                  label="Map view"
                  options={VIEW_OPTIONS}
                  value={viewMode}
                  onChange={(v) => {
                    setViewMode(v)
                    setPairFilter(null)
                  }}
                />
                <label className="sr-only" htmlFor="map-mode">Routes to show</label>
                <select id="map-mode" className="select" value={mapMode} onChange={(e) => setMapMode(e.target.value as MapMode)} title={MAP_MODES.find((m) => m.value === mapMode)?.hint}>
                  {MAP_MODES.map((m) => (
                    <option key={m.value} value={m.value}>{m.label}</option>
                  ))}
                </select>
                <input type="search" className="input input-search" placeholder="Find workload or zone" value={mapSearch} onChange={(e) => setMapSearch(e.target.value)} aria-label="Find on map" style={{ width: 200 }} />
                <button type="button" className="btn" onClick={() => setMapFullscreen((v) => !v)} aria-pressed={mapFullscreen} title={mapFullscreen ? 'Exit fullscreen (Esc)' : 'Fullscreen'}>
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" aria-hidden="true">{mapFullscreen ? <path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5" /> : <path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" />}</svg>
                  {mapFullscreen ? 'Exit' : 'Expand'}
                </button>
              </div>
            </div>
            <div className="map-meta">
              <MapLegend viewMode={viewMode} />
              {hiddenCount > 0 && <span>{hiddenCount} more route{hiddenCount === 1 ? '' : 's'} hidden by the route limit</span>}
              {pairFilter && (
                <span className="filter-chip">
                  <span>{pairFilter.srcLabel} → {pairFilter.dstLabel}</span>
                  <button type="button" onClick={() => setPairFilter(null)} aria-label="Clear pair filter">×</button>
                </span>
              )}
            </div>
            {mapFullscreen && <div className="backdrop" onClick={() => setMapFullscreen(false)} aria-hidden="true" />}
            <div className={`canvas${viewMode === 'workload' ? ' tall' : ''}${mapFullscreen ? ' fullscreen' : ''}`} role="region" aria-label="Traffic map. Tab to reach route labels and boxes; Enter opens details."
              onKeyDown={(e) => {
                // ReactFlow wraps each node in a focusable div with its own key handling, so
                // Enter/Space on a focused node is handled here: toggle focus mode for that node.
                if (e.key !== 'Enter' && e.key !== ' ') return
                const id = (e.target as HTMLElement).closest('.react-flow__node')?.getAttribute('data-id')
                if (!id) return
                e.preventDefault()
                setFocusedNodeId((cur) => (cur === id ? null : id))
              }}>
              {focusedNodeId && (
                <div className="canvas-chip">
                  <span>Focused: {nodesById.get(focusedNodeId)?.label ?? focusedNodeId}</span>
                  <button type="button" onClick={() => setFocusedNodeId(null)} aria-label="Clear focus">✕</button>
                </div>
              )}
              {dataStatus === 'loading' ? (
                <div className="empty-state"><strong>Loading traffic map</strong></div>
              ) : dataStatus === 'error' && allEntries.length === 0 ? (
                <div className="empty-state error"><strong>Couldn't load the map</strong><span>{mapData.error}</span></div>
              ) : dataStatus === 'no-data' ? (
                <div className="empty-state"><strong>No cross-AZ traffic yet</strong><span>The collector has no data for this window. Try a shorter range or wait for the next scrape.</span></div>
              ) : dataStatus === 'no-match' ? (
                <div className="empty-state">
                  <strong>No routes match these filters</strong>
                  <button type="button" className="btn" onClick={() => setFilters(emptyFilters())}>Reset filters</button>
                </div>
              ) : flowGraph.pairs.length === 0 ? (
                <div className="empty-state"><strong>No cross-AZ traffic in this window</strong></div>
              ) : (
                <ReactFlowProvider>
                  <ReactFlow
                    nodes={displayNodes}
                    edges={edges}
                    nodeTypes={nodeTypes}
                    edgeTypes={edgeTypes}
                    onNodesChange={onNodesChange}
                    onNodeDragStop={(_, node) => {
                      nodePositionsRef.current.set(viewMode + ':' + node.id, node.position)
                    }}
                    onPaneClick={() => setFocusedNodeId(null)}
                    fitView
                    minZoom={0.15}
                    maxZoom={3}
                    edgesFocusable={false}
                    colorMode={theme}
                    proOptions={{ hideAttribution: true }}
                  >
                    <Background gap={22} size={1.2} color="var(--grid-dot)" />
                    <Controls showInteractive={false} aria-label="Zoom controls" />
                    <RefitOnViewChange viewMode={viewMode} nodeCount={nodes.length} />
                  </ReactFlow>
                </ReactFlowProvider>
              )}
              {drillDown && (
                <EdgeDrillDownPanel
                  selection={drillDown}
                  onClose={closeDrillDown}
                  onSelectPair={(p: WorkloadPairBreakdown) => {
                    setPairFilter({ srcKey: p.srcKey, dstKey: p.dstKey, srcLabel: p.srcLabel, dstLabel: p.dstLabel })
                    setViewMode('workload')
                    setDrillDown(null)
                  }}
                />
              )}
              {selectedRoute && mapData.data && (
                <RouteDetailsPanel
                  entry={selectedRoute}
                  totalCrossAZCostUSD={summary.totalCostUSD}
                  pricePerGBUSD={mapData.data.price_per_gb_usd}
                  rangeStartUTC={mapData.data.range_start_utc}
                  rangeEndUTC={mapData.data.range_end_utc}
                  serverTimeUTC={mapData.data.server_time_utc}
                  onClose={closeRouteDetails}
                />
              )}
            </div>
          </section>

          <TopOffendersTable
            entries={pairScopedEntries}
            totalCrossAZCostUSD={summary.totalCostUSD}
            range={mapRange}
            onSelectRoute={(e) => {
              setDrillDown(null)
              setSelectedRoute(e)
            }}
            collapsed={offendersCollapsed}
            onToggleCollapsed={() => setOffendersCollapsed((c) => !c)}
          />

          <div className="explainer">
            <span aria-hidden="true">ⓘ</span>
            <span>
              <b>How cost is calculated:</b> AWS bills cross-AZ transfer on both sides of a connection, ${(mapData.data?.price_per_gb_direction_usd ?? costs?.totals.price_per_gb_direction_usd ?? 0.01).toFixed(3)}/GB out of the sender's zone plus the same into the receiver's, so every observed GB costs <b>{fmtUSD(mapData.data?.price_per_gb_usd ?? costs?.totals.price_per_gb_usd ?? 0.02)}/GB</b>. Same-zone traffic is free.{' '}
              <a href="https://github.com/gargkrishna730/zonetax/blob/main/docs/accuracy.md" target="_blank" rel="noreferrer">How accurate is this?</a>
            </span>
          </div>

          <details className="card disclosure">
            <summary><span className="chev" aria-hidden="true">›</span>Collector session details</summary>
            <KpiPanel costs={costs} fetchError={fetchError} />
          </details>
        </main>
      </div>

      <footer className="footer">
        ZoneTax ·{' '}
        <a href="https://github.com/gargkrishna730/zonetax" target="_blank" rel="noreferrer">github.com/gargkrishna730/zonetax</a>
      </footer>
    </div>
  )
}
