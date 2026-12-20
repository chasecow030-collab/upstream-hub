/* Lucian UX/UI Prompt #299 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#299 */
import { useMemo, useState } from "react"
import { Button } from "@/components/ui/button"
import type { AccountQuotas, MainSiteAccount } from "@/lib/api-types"
import type { Group } from "./main-site-status"
import { QuotaBar, quotaHigh, useAccountQuotas, useFiveHourQuery } from "./main-site-quotas"
import { accountReasons } from "./account-reasons"

const states = {
  available: "可用",
  ...accountReasons,
} satisfies Record<MainSiteAccount["state"], string>

const pageSize = 8
const localTime = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23",
})

export function MainSiteAccountList({ items, included, groups }: {
  items: MainSiteAccount[]; included?: AccountQuotas; groups: Group[]
}) {
  const quotas = useAccountQuotas(items, included)
  const manual = useFiveHourQuery()
  const fiveHour = (item: MainSiteAccount) => manual.resolve(item, quotas.data?.[item.id]?.fiveHour)
  const [forecast, setForecast] = useState(false)
  const [search, setSearch] = useState("")
  const [platform, setPlatform] = useState("")
  const [status, setStatus] = useState("")
  const [page, setPage] = useState(1)
  const platforms = useMemo(() => {
    const options = new Set(items.map(item => item.platform).filter(Boolean))
    // Keep the selected value visible if a refresh removes its last account.
    if (platform) options.add(platform)
    return [...options].sort()
  }, [items, platform])
  const matches = useMemo(() => {
    const query = search.trim().toLowerCase()
    // The lite response has group IDs only. Reuse names already visible in the monitor.
    const names = new Map(groups.map(g => [g.id, g.name]))
    return items.map(item => item.group || !item.groupId ? item : {
      ...item, group: names.get(item.groupId) || "#" + item.groupId,
    }).filter(item =>
      (!platform || item.platform === platform) &&
      (!status || (status === "blocked" ? item.state !== "available" : item.state === status)) &&
      (!query || (item.name + " #" + item.id + " " + item.group + " " + item.platform).toLowerCase().includes(query))
    )
  }, [items, groups, platform, search, status])

  const pages = Math.max(1, Math.ceil(matches.length / pageSize))
  const current = Math.min(page, pages)
  const start = (current - 1) * pageSize
  const visible = matches.slice(start, start + pageSize)
  const quotaStatus = quotas.error ? "failed" : quotas.data ? "ready" : "loading"
  const missingQuota = quotaStatus === "ready" && visible.some(item => {
    const quota = quotas.data?.[item.id]
    return !fiveHour(item) || !quota?.sevenDay
  })
  const highCount = matches.filter(item => {
    const quota = quotas.data?.[item.id]
    return quotaHigh(fiveHour(item)) || quotaHigh(quota?.sevenDay)
  }).length
  const filtered = !!(search || platform || status)
  function reset() {
    setSearch("")
    setPlatform("")
    setStatus("")
    setPage(1)
  }

  return <section className={"account-list u299" + (forecast ? " is-fc" : "") + (highCount ? " is-warn" : "")} aria-labelledby="accountTitle">
    <div className="monitor-toolbar account-toolbar">
      <h2 id="accountTitle">账号列表 <span aria-live="polite">{matches.length} 个</span></h2>
      <div className="monitor-window account-filters">
        <select aria-label="按账号平台筛选" value={platform} onChange={e => { setPlatform(e.target.value); setPage(1) }}>
          <option value="">全部平台</option>
          {platforms.map(p => <option key={p} value={p}>{p}</option>)}
        </select>
        <select aria-label="按账号状态筛选" value={status} onChange={e => { setStatus(e.target.value); setPage(1) }}>
          <option value="">全部状态</option>
          <option value="blocked">全部不可用</option>
          {Object.entries(states).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
        </select>
        {filtered && <Button type="button" size="sm" variant="link" aria-label="清空筛选" onClick={reset}>清空</Button>}
      </div>
      <button type="button" role="switch" aria-checked={forecast} className="u299-fc"
        title="按当前窗口内的平均用量估算" onClick={() => setForecast(v => !v)}>
        查看预测<i aria-hidden="true" />
      </button>
      <input type="search" className="monitor-search" value={search} onChange={e => { setSearch(e.target.value); setPage(1) }}
        aria-label="搜索账号名称、ID、分组或平台" placeholder="搜索账号、ID 或分组" />
    </div>
    <div className="u299-banner" role="status">
      {highCount > 0 && <div className="u299-wn"><i aria-hidden="true">!</i>
        {highCount} 个账号的 5h 或周额度已用 ≥ 80%
      </div>}
    </div>
    {quotas.error && <p role="status" className="account-warning">
      {quotas.error} <Button type="button" variant="link" size="sm" onClick={quotas.refetch}>重试</Button>
    </p>}
    {manual.dialog}
    {missingQuota && <p className="u299-note">“未提供”表示主站账号列表没有返回该时段的用量。Hub 不会自动查询单个账号。</p>}
    {forecast && <p className="u299-note">按本窗口截至采样时的平均用量估算，虚线表示预计新增用量。</p>}
    {!matches.length ? <p role="status" className="account-empty">
      {items.length ? "没有匹配的账号，请调整筛选条件。" : "当前凭据下暂无可见账号。"}
    </p> : <table aria-label="主站账号列表">
      <thead><tr>
        <th scope="col">账号名称 / ID</th><th scope="col">平台</th>
        <th scope="col" title="多组账号仅显示主站返回的首个分组">分组</th>
        <th scope="col">额度用量 · 5 小时 / 7 天</th>
        <th scope="col">当前状态</th><th scope="col">限制到期</th>
      </tr></thead>
      <tbody>{visible.map(item => {
        const five = fiveHour(item)
        const weekly = quotas.data?.[item.id]?.sevenDay
        const fiveLimited = item.state === "limited" && item.until && five?.resetAt && five.percent >= 100
          && Date.parse(five.resetAt) > Date.now() && Math.abs(Date.parse(five.resetAt) - Date.parse(item.until)) <= 60000
          && !(weekly && weekly.percent >= 100 && (!weekly.resetAt || Date.parse(weekly.resetAt) > Date.now()))
        return <tr key={item.id}>
        <td className="account-name"><bdi>{item.name || "未命名账号"}</bdi> <small>#{item.id}</small></td>
        <td className="account-platform">{item.platform || "—"}</td>
        <td className="account-group">{item.group || "—"}</td>
        <td className="account-quotas"><div className="u299-ls">
          <QuotaBar hours={5} usage={five} forecast={forecast} status={quotaStatus}
            action={item.canQueryFiveHour && <Button type="button" className="five-hour-query" size="sm" variant="link"
              disabled={manual.busy !== null} onClick={() => manual.query(item)} aria-label={"查 5h · 账号 #" + item.id}>
              {manual.busy === item.id ? "查询中…" : "查 5h"}
            </Button>} />
          <QuotaBar hours={168} usage={weekly} forecast={forecast} status={quotaStatus} />
        </div></td>
        <td className="account-state"><span className="reason-state" data-state={item.state}>{fiveLimited ? "5h 限流中" : states[item.state]}</span></td>
        <td className="account-end">{item.until
          ? <time dateTime={item.until} title={new Date(item.until).toLocaleString("zh-CN")}>{localTime.format(new Date(item.until))}</time>
          : "—"}</td>
      </tr>})}</tbody>
    </table>}
    {pages > 1 && <nav aria-label="账号列表分页" className="u449-nav account-pager">
      <Button type="button" variant="ghost" size="sm" disabled={current === 1} onClick={() => setPage(current - 1)}>上一页</Button>
      <span aria-live="polite">{current} / {pages}</span>
      <Button type="button" variant="ghost" size="sm" disabled={current === pages} onClick={() => setPage(current + 1)}>下一页</Button>
    </nav>}
  </section>
}
