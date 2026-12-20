/* Lucian UX/UI Prompt #238 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#238 */
import "./main-site-layout.css"
import { useCallback, useEffect, useState } from "react"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { apiFetch } from "@/lib/api"
import { useRefreshTick } from "@/lib/refresh-context"
import type { MainSiteAccountQuery } from "@/lib/queries"
import { MainSiteAccountList } from "./main-site-accounts"
import { MainSiteVerification } from "./main-site-verification"
import { GroupStatus, percent, states, type Group } from "./main-site-status"

type Report = { groups: Group[]; rate_groups?: Group[]; warning?: string; turnstile_site_key?: string }
const windows = { "90m": "90 分钟", "24h": "24 小时", "7d": "7 天", "30d": "30 天" }

export function MainSiteMonitor({ accounts }: { accounts: MainSiteAccountQuery }) {
  const counts = accounts.data
  const [range, setRange] = useState("24h")
  const [report, setReport] = useState<Report | null>(null)
  const [checked, setChecked] = useState("")
  const [error, setError] = useState("")
  const [search, setSearch] = useState("")
  const [status, setStatus] = useState("全部")
  const [retry, setRetry] = useState(0)
  const [expanded, setExpanded] = useState(true)
  const [reasonsOpen, setReasonsOpen] = useState(false)
  const tick = useRefreshTick()
  const onVerified = useCallback(() => {
    setReport(null)
    setRetry(n => n + 1)
  }, [])

  useEffect(() => {
    const ctl = new AbortController()
    setError("")
    apiFetch<Report>("/main-site/monitor?range=" + range, { signal: ctl.signal })
      .then(data => {
        if (ctl.signal.aborted) return
        setReport(data)
        setChecked(new Date().toLocaleTimeString("zh-CN", { hour12: false }))
      })
      .catch((reason: Error) => { if (!ctl.signal.aborted) setError(reason.message || "主站请求失败") })
    return () => ctl.abort()
  }, [range, tick, retry])

  const siteKey = report?.turnstile_site_key
  const ratesOnly = !!report?.rate_groups
  const groups = report?.rate_groups ?? report?.groups ?? []
  const issues = groups.filter(g => g.health !== "健康")
  const hasReasons = !error && !report?.warning && issues.length > 0
  const eligible = groups.flatMap(g => g.cache === null ? [] : [g.cache])
  const mean = eligible.length ? eligible.reduce((sum, value) => sum + value, 0) / eligible.length : null
  const visible = groups.filter(g => (ratesOnly || status === "全部" || g.health === status) &&
    (g.name + " " + g.platform).toLowerCase().includes(search.trim().toLowerCase()))
  const severity = !report || error || report.warning || !groups.length ? "无数据"
    : groups.some(g => g.health === "异常") ? "异常"
    : groups.some(g => g.health === "警告") ? "警告"
    : issues.length ? "无数据" : "健康"
  const summary = error ? "分组读取失败" : !report ? "正在检查分组" : siteKey ? "主站登录待验证" : report.warning ? "分组监控暂不可用"
    : !groups.length ? "暂无启用分组" : !issues.length ? "所有分组正常"
    : severity === "无数据" ? issues.length + " 个分组暂无数据" : issues.length + " 个分组需要关注"

  return <Card className="hub-monitor u238 mx-auto w-full min-w-0 gap-4 text-center">
    <CardHeader className="monitor-header u238-hd" data-state={severity}>
      <div className="u238-heading">
        <span className="u238-pu" aria-hidden="true" />
        <div>
          <CardTitle className="monitor-title" role="status">{summary}</CardTitle>
          <small>AstrBot · 主站监控{checked && report && !error && " · " + checked}</small>
        </div>
      </div>
      <div className="monitor-stats">
        <div className="monitor-stat"><span>启用分组数</span><strong>{report && !error ? groups.length : "—"}</strong></div>
        <button type="button" className="monitor-stat health-toggle" disabled={!hasReasons}
          aria-controls="healthReasons" aria-expanded={hasReasons && reasonsOpen}
          onClick={() => setReasonsOpen(open => !open)}>
          <span>健康分组</span><strong>{!report || error || report.warning ? "—" : (groups.length - issues.length) + " / " + groups.length}</strong>
        </button>
        <div className="monitor-stat"><span>平均缓存命中率</span><strong>{report && !error && !report.warning ? percent(mean) : "—"}</strong></div>
      </div>
      <div className="monitor-actions">
      <label className="monitor-window">统计窗口
        <select aria-label="统计窗口" value={range} onChange={e => { setReport(null); setRange(e.target.value) }}>
          {Object.entries(windows).map(([value, title]) => <option key={value} value={value}>{title}</option>)}
        </select>
      </label>
      <button type="button" className="monitor-toggle" title={expanded ? "收起主站分组" : "展示主站分组"} aria-controls="groupDetails" aria-expanded={expanded}
        disabled={!report || !!error || groups.length === 0} onClick={() => setExpanded(open => !open)}>
        {expanded ? "收起" : "展示"}<span className="group-toggle-label">分组</span>
      </button>
      </div>
    </CardHeader>
    <CardContent className="space-y-3 text-sm">
      {(error || report?.warning) && <div className="monitor-notice">
        <span role={error ? "alert" : "status"}>{error || report?.warning}</span>
        {siteKey && !error
          ? <MainSiteVerification key={siteKey} siteKey={siteKey} onVerified={onVerified} />
          : <button type="button" className="underline" data-ux-button="link" onClick={() => setRetry(n => n + 1)}>重试</button>}
      </div>}
      <div id="accountDetails" tabIndex={-1}>
        {accounts.error ? <p className="account-warning" role="status">
          账号监控 · {accounts.error}{" "}
          <button type="button" className="underline" data-ux-button="link" onClick={accounts.refetch}>重试</button>
        </p> : !counts ? <p className="account-empty" role="status">正在读取账号列表…</p>
          : counts.items ? <MainSiteAccountList items={counts.items} included={counts.quotas} groups={groups} />
          : <p className="account-empty" role="status">匿名访问仅显示账号数量，登录 Hub 后可查看明细。</p>}
      </div>
      {error ? null : !report ? <p role="status">正在读取主站…</p>
        : <>
          {hasReasons && <ul id="healthReasons" hidden={!reasonsOpen} className="monitor-reasons" aria-label="分组状态说明">
            {issues.map((g,i) => <li key={i}>
              <b>{g.name}</b><span className="reason-state" data-state={g.health}>{g.health}</span>
              <span>{g.reasons?.join("；") || "主站未提供具体原因"}</span>
            </li>)}
          </ul>}
          {!groups.length ? <p>主站暂无启用的倍率分组。</p> : <>
            <div id="groupDetails" hidden={!expanded}>
              <div className="monitor-toolbar">
                <h2>{ratesOnly ? "分组倍率" : "主站分组"}</h2>
                {!ratesOnly && <div className="monitor-tabs" role="group" aria-label="按渠道状态筛选">
                  {["全部", ...states].map(s =>
                    <button key={s} type="button" aria-pressed={s === status} onClick={() => setStatus(s)}>{s}</button>
                  )}
                </div>}
                <input type="search" value={search} onChange={e => setSearch(e.target.value)} aria-label="搜索分组或平台" placeholder="搜索分组或平台" className="monitor-search" />
              </div>
              {ratesOnly ? <ul className="monitor-rate-list">
                {visible.map(g => <li key={g.id || g.platform + "/" + g.name}>
                  <strong>{g.name}</strong><span className="u238-platform">{g.platform}</span>
                  <span className="monitor-chip">{g.rate}×</span>
                  {g.peak !== null && <span className="monitor-chip">高峰 {g.peak}×</span>}
                  {g.markup !== null && <span className="monitor-chip">动态 +{g.markup}×</span>}
                </li>)}
              </ul> : <div className="u238-ls">
                {visible.map((g, i) => <GroupStatus key={g.id || g.platform + "/" + g.name} group={g} row={i} />)}
              </div>}
              {!visible.length && <p className="py-2">没有匹配的分组。</p>}
            </div>
          </>}
        </>}
    </CardContent>
  </Card>
}
