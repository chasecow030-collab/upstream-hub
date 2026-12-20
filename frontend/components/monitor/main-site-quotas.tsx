/* Lucian UX/UI Prompt #299 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#299 */
import { useEffect, useState, type ReactNode } from "react"
import { useConfirm } from "@/components/ui/confirm-dialog"
import { toast } from "sonner"
import { apiFetch } from "@/lib/api"
import type { AccountQuotas, MainSiteAccount, WindowUsage } from "@/lib/api-types"
import "./main-site-quotas.css"

const local = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23",
})
const amount = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 4 })
const percent = (v: number) => amount.format(v) + "%"

// Fetch after the new account snapshot arrives so an empty list or an
// anonymous session never starts a quota request for the previous snapshot.
export function useAccountQuotas(items: MainSiteAccount[], included?: AccountQuotas) {
  const [data, setData] = useState<AccountQuotas | null>(null)
  const [error, setError] = useState("")
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    if (included || !items.length) {
      setData(null)
      setError("")
      return
    }
    const ctl = new AbortController()
    setError("")
    apiFetch<AccountQuotas>("/main-site/account-quotas", { signal: ctl.signal, cache: "no-store" })
      .then(result => { if (!ctl.signal.aborted) setData(result) })
      .catch((reason: Error) => {
        if (!ctl.signal.aborted) {
          setData(null)
          setError(reason.message || "无法读取额度")
        }
      })
    return () => ctl.abort()
  }, [items, included, retry])
  return { data: included ?? data, error: included ? "" : error, refetch: () => setRetry(n => n + 1) }
}

// Manual results live on this page only. Never schedule an upstream usage
// request from an effect, including when a measurement expires.
export function useFiveHourQuery() {
  const { confirm, dialog } = useConfirm()
  const [busy, setBusy] = useState<string | null>(null)
  const [samples, setSamples] = useState<Record<string, {
    usage: WindowUsage; expires: number; until?: string
  }>>({})

  async function query(item: MainSiteAccount) {
    if (busy || !item.canQueryFiveHour) return
    if (!await confirm({
      title: "查询账号 #" + item.id + " 的 5h 用量？",
      description: "仅查询这个账号一次。主站可能自动更新额度缓存或续期令牌。若要保持主站零改动，请取消。",
      confirmLabel: "确认查询",
    })) return
    setBusy(item.id)
    try {
      const usage = await apiFetch<WindowUsage>("/main-site/accounts/" + item.id + "/five-hour", {
        method: "POST", cache: "no-store", body: JSON.stringify({ confirm: true }),
      })
      if (!Number.isFinite(usage?.percent) || usage.percent < 0) throw new Error("没有有效的 5h 用量")
      setSamples(prev => ({ ...prev, [item.id]: { usage, expires: Date.now() + 300000, until: item.until } }))
    } catch (err) {
      toast.error("账号 #" + item.id + " · " + (err instanceof Error ? err.message : "5h 查询失败"))
    } finally {
      setBusy(null)
    }
  }
  function resolve(item: MainSiteAccount, listed?: WindowUsage) {
    if (!item.canQueryFiveHour || (listed && !expired(listed))) return listed
    const sample = samples[item.id]
    if (!sample || sample.until !== item.until || Date.now() >= sample.expires) return listed
    return sample.usage
  }
  return { query, resolve, busy, dialog }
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

export function QuotaBar({ hours, usage: q, forecast, status, action }: {
  hours: 5 | 168; usage?: WindowUsage; forecast: boolean; status: "loading" | "failed" | "ready"
  action?: ReactNode
}) {
  const label = hours === 5 ? "5h 限额" : "周额度"
  const [focused, setFocused] = useState(false)
  if (!q || expired(q)) {
    const message = status === "loading" ? "读取中" : status === "failed" ? "读取失败" : q ? "待更新" : "未提供"
    return <div className="u299-rw u299-empty">
      <div className="u299-tp">{label}<span>{message}</span></div>
      <div className="u299-tr" aria-hidden="true" />
      {action}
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
