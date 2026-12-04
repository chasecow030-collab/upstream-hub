import "./main-site-layout.css"
import { useEffect, useState } from "react"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { apiFetch } from "@/lib/api"
import { useRefreshTick } from "@/lib/refresh-context"

type Health = "健康" | "警告" | "异常" | "无数据"
type Group = {
  name: string
  platform: string
  rate: number
  peak: number | null
  markup: number | null
  health: Health
  cache: number | null
  availability: number | null
  latency: number | null
  reasons?: string[]
  history: Health[]
}
type Report = { groups: Group[]; warning?: string }
const colors: Record<Health, string> = {
  健康: "bg-emerald-500", 警告: "bg-amber-400", 异常: "bg-red-500", 无数据: "bg-muted-foreground/25",
}
const percent = (n: number | null) => n === null ? "无数据" : (n * 100).toFixed(1) + "%"
const windows = { "90m": "90 分钟", "24h": "24 小时", "7d": "7 天", "30d": "30 天" }

export function MainSiteMonitor() {
  const [range, setRange] = useState("24h")
  const [report, setReport] = useState<Report | null>(null)
  const [error, setError] = useState("")
  const [search, setSearch] = useState("")
  const [status, setStatus] = useState("全部")
  const [retry, setRetry] = useState(0)
  const [expanded, setExpanded] = useState(true)
  const [reasonsOpen, setReasonsOpen] = useState(false)
  const tick = useRefreshTick()

  useEffect(() => {
    const ctl = new AbortController()
    setError("")
    apiFetch<Report>("/main-site/monitor?range=" + range, { signal: ctl.signal })
      .then(data => { if (!ctl.signal.aborted) setReport(data) })
      .catch((reason: Error) => { if (!ctl.signal.aborted) setError(reason.message || "主站请求失败") })
    return () => ctl.abort()
  }, [range, tick, retry])

  const groups = report?.groups ?? []
  const issues = groups.filter(g => g.health !== "健康")
  const hasReasons = !error && !report?.warning && issues.length > 0
  const eligible = groups.flatMap(g => g.cache === null ? [] : [g.cache])
  const mean = eligible.length ? eligible.reduce((sum, value) => sum + value, 0) / eligible.length : null
  const visible = groups.filter(g => (status === "全部" || g.health === status) &&
    (g.name + " " + g.platform).toLowerCase().includes(search.trim().toLowerCase()))
  return <Card className="hub-monitor mx-auto w-full min-w-0 gap-4 text-center">
    <CardHeader className="monitor-header mx-6 !px-0">
      <CardTitle className="monitor-title">AstrBot · 主站监控</CardTitle>
      <div className="monitor-stats">
        <div className="monitor-stat"><span>启用分组数</span><strong>{report && !error ? groups.length : "—"}</strong></div>
        <button type="button" className="monitor-stat health-toggle" disabled={!hasReasons}
          aria-controls="healthReasons" aria-expanded={hasReasons && reasonsOpen}
          onClick={() => setReasonsOpen(open => !open)}>
          <span>健康分组</span><strong>{!report || error ? "—" : report.warning ? "无数据" : (groups.length - issues.length) + " / " + groups.length}</strong>
        </button>
        <div className="monitor-stat"><span>平均缓存命中率</span><strong>{report && !error ? percent(mean) : "—"}</strong></div>
      </div>
      <div className="monitor-actions">
      <label className="monitor-window">统计窗口
        <select value={range} onChange={e => { setReport(null); setRange(e.target.value) }}>
          {Object.entries(windows).map(([value, title]) => <option key={value} value={value}>{title}</option>)}
        </select>
      </label>
      <button type="button" className="monitor-toggle" aria-controls="groupDetails" aria-expanded={expanded}
        disabled={!report || !!error || groups.length === 0} onClick={() => setExpanded(open => !open)}>
        {expanded ? "收起" : "展示"}
      </button>
      </div>
    </CardHeader>
    <CardContent className="space-y-3 text-sm">
      {error ? <p role="alert">{error} <button className="underline" onClick={() => setRetry(n => n + 1)}>重试</button></p>
        : !report ? <p role="status">正在读取主站…</p>
        : <>
          {report.warning && <p className="text-amber-700 dark:text-amber-400">{report.warning}</p>}
          {hasReasons && <ul id="healthReasons" hidden={!reasonsOpen} className="monitor-reasons" aria-label="分组状态说明">
            {issues.map((g,i) => <li key={i}>
              <b>{g.name}</b><span className="reason-state" data-state={g.health}>{g.health}</span>
              <span>{g.reasons?.join("；") || "主站未提供具体原因"}</span>
            </li>)}
          </ul>}
          {!groups.length ? <p>主站暂无启用的倍率分组。</p> : <>
            <div id="groupDetails" hidden={!expanded}>
              <div className="monitor-toolbar">
                <h2>主站分组</h2>
                <div className="monitor-tabs" role="group" aria-label="按渠道状态筛选">
                  {["全部", ...Object.keys(colors)].map(s =>
                    <button key={s} type="button" aria-pressed={s === status} onClick={() => setStatus(s)}>{s}</button>
                  )}
                </div>
                <input type="search" value={search} onChange={e => setSearch(e.target.value)} aria-label="搜索分组或平台" placeholder="搜索分组或平台" className="monitor-search" />
              </div>
              <div className="overflow-x-auto"><table className="w-full whitespace-nowrap text-center text-xs">
                <thead><tr>{["分组 / 平台", "倍率", "状态", "可用率", "首 token 延迟", "缓存率", "最近 30 个时段"].map(h => <th className="px-2 py-2" key={h}>{h}</th>)}</tr></thead>
                <tbody>{visible.map((g,i) => <tr key={i} className="border-t">
                  <td className="p-2">{g.name}{g.platform && <div><span className="monitor-chip platform-chip">{g.platform}</span></div>}</td>
                  <td className="p-2"><span className="monitor-chip rate-chip">{g.rate}×</span>{g.peak !== null && <div><span className="monitor-chip rate-chip">高峰 {g.peak}×</span></div>}{g.markup !== null && <div><span className="monitor-chip rate-chip">动态 +{g.markup}×</span></div>}</td>
                  <td className="p-2">{g.health}</td><td className="p-2">{percent(g.availability)}</td>
                  <td className="p-2">{g.latency === null ? "无数据" : Math.round(g.latency) + " ms"}</td><td className="p-2">{percent(g.cache)}</td>
                  <td className="p-2"><div className="flex justify-center gap-px">{Array.from({length:30},(_,idx) => {
                    const state = g.history[idx - (30 - g.history.length)] ?? "无数据"
                    return <span key={idx} title={state} aria-label={state} className={"inline-block h-3 w-1.5 rounded-sm " + colors[state]} />
                  })}</div></td>
                </tr>)}</tbody>
              </table></div>
              {!visible.length && <p className="py-2">没有匹配的分组。</p>}
            </div>
          </>}
        </>}
    </CardContent>
  </Card>
}
