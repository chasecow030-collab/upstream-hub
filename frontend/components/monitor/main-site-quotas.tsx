/* Lucian UX/UI Prompt #299 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#299 */
import { useEffect, useState } from "react"
import { apiFetch } from "@/lib/api"
import type { MainSiteAccount } from "@/lib/api-types"
import "./main-site-quotas.css"

type WindowUsage = {
  percent: number
  usedUSD?: number
  limitUSD?: number
  resetAt?: string
  sampledAt?: string
}
type Quotas = Record<string, { fiveHour?: WindowUsage; sevenDay?: WindowUsage }>
const local = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23",
})
const amount = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 4 })
const percent = (v: number) => amount.format(v) + "%"

// Fetch after the new account snapshot arrives so an empty list or an
// anonymous session never starts a quota request for the previous snapshot.
export function useAccountQuotas(items: MainSiteAccount[]) {
  const [data, setData] = useState<Quotas | null>(null)
  const [error, setError] = useState("")
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    if (!items.length) {
      setData(null)
      setError("")
      return
    }
    const ctl = new AbortController()
    setError("")
    apiFetch<Quotas>("/main-site/account-quotas", { signal: ctl.signal, cache: "no-store" })
      .then(result => { if (!ctl.signal.aborted) setData(result) })
      .catch((reason: Error) => {
        if (!ctl.signal.aborted) {
          setData(null)
          setError(reason.message || "无法读取额度")
        }
      })
    return () => ctl.abort()
  }, [items, retry])
  return { data, error, refetch: () => setRetry(n => n + 1) }
}

function expired(q: WindowUsage) {
  return !!q.resetAt && Date.parse(q.resetAt) <= Date.now()
}

export function quotaHigh(q?: WindowUsage) {
  return !!q && !expired(q) && q.percent >= 80
}

// Extrapolate only from a timestamped provider sample in this window.
// No local usage history or synthetic increments are stored.
function project(q: WindowUsage, hours: number) {
  if (!q.resetAt || !q.sampledAt || q.percent >= 100) return null
  const duration = hours * 3600000
  const start = Date.parse(q.resetAt) - duration
  const sample = Date.parse(q.sampledAt)
  const elapsed = sample - start
  if (elapsed < 300000 || elapsed >= duration || sample > Date.now()) return null
  const endPercent = q.percent * duration / elapsed
  const hit = endPercent > 100 ? start + duration * 100 / endPercent : null
  return { endPercent, hit }
}

export function QuotaBar({ hours, usage: q, forecast, loading }: {
  hours: 5 | 168; usage?: WindowUsage; forecast: boolean; loading: boolean
}) {
  const label = hours === 5 ? "5h 限额" : "周额度"
  const [focused, setFocused] = useState(false)
  if (!q || expired(q)) {
    return <div className="u299-rw u299-empty">
      <div className="u299-tp">{label}<span>{loading ? "读取中" : q ? "待更新" : "暂无数据"}</span></div>
      <div className="u299-tr" aria-hidden="true" />
    </div>
  }
  const p = Math.min(100, q.percent)
  const estimated = project(q, hours)
  const high = p >= 100 ? " is-max" : p >= 80 ? " is-hi" : ""
  const dollars = q.usedUSD != null && q.limitUSD != null
    ? "$" + amount.format(q.usedUSD) + " / $" + amount.format(q.limitUSD)
    : ""
  const tooltip = [
    "已用 " + percent(q.percent) + " · 剩余 " + percent(100 - p),
    dollars, q.sampledAt && "采样 " + local.format(Date.parse(q.sampledAt)),
  ].filter(Boolean).join(" · ")
  return <div className={"u299-rw" + high + (focused ? " g-hov" : "")}>
    <div className="u299-tp"><span>{label}</span><b>{percent(q.percent)}</b></div>
    <div className="u299-tr" role="progressbar" tabIndex={0}
      aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={p} aria-valuetext={tooltip}
      onFocus={() => setFocused(true)} onBlur={() => setFocused(false)}
      onKeyDown={e => { if (e.key === "Escape") setFocused(false) }}
      onPointerDown={e => { e.currentTarget.focus({ preventScroll: true }); setFocused(true) }}>
      <span className={"u299-fl" + high} style={{ width: p + "%" }} />
      {estimated && <span className={"u299-fx" + (estimated.hit ? " is-over" : "")}
        style={{ left: p + "%", width: Math.max(0, Math.min(estimated.endPercent, 100) - p) + "%" }} />}
      <span className="u299-lm" aria-hidden="true" />
      <span className="u299-tt" aria-hidden="true">{tooltip}</span>
    </div>
    <small>{q.resetAt ? <time dateTime={q.resetAt}>{local.format(Date.parse(q.resetAt))} 重置</time> : dollars || "重置时间未知"}</small>
    <span className={"u299-ov" + (estimated?.hit ? " is-over" : "")} aria-hidden={!forecast}>
      {p >= 100 ? "已达上限" : !estimated ? "预测数据不足"
        : estimated.hit ? "预计 " + local.format(estimated.hit) + " 用尽"
        : "预计使用 " + percent(estimated.endPercent)}
    </span>
  </div>
}
