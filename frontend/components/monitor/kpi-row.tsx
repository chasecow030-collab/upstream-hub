/* Lucian UX/UI Prompt #426, #420 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#426 */
"use client"

import { UsersRound, ArrowUpRight, DollarSign, Activity, Wallet, ChartNoAxesCombined } from "lucide-react"
import { cn } from "@/lib/utils"
import type { MainSiteAccount } from "@/lib/api-types"
import { accountReasons } from "./account-reasons"
import { type MainSiteAccountQuery, useDashboardSummary, useRateChanges } from "@/lib/queries"
import { money } from "@/lib/format"
import type { LucideIcon } from "lucide-react"
import type { ReactNode } from "react"

interface Kpi {
  label: string
  value: ReactNode
  icon: LucideIcon
  footer: ReactNode
}

function countTodayChanges(changes: { changed_at: string }[]) {
  const startOfDay = new Date()
  startOfDay.setHours(0, 0, 0, 0)
  return changes.filter((c) => new Date(c.changed_at) >= startOfDay).length
}

function accountSummary({ data, error }: MainSiteAccountQuery) {
  if (error) return "读取失败，查看详情"
  if (!data) return "正在读取…"
  if (!data.total) return "暂无账号"
  if (data.available === data.total) return "全部可用"

  // Anonymous snapshots contain counts only. Never infer a reason from a missing list.
  const fallback = (data.total - data.available) + " 个暂不可用"
  if (data.items?.length !== data.total) return fallback
  const totals = new Map<MainSiteAccount["state"], number>()
  for (const { state } of data.items) {
    if (state !== "available" && !Object.hasOwn(accountReasons, state)) return fallback
    totals.set(state, (totals.get(state) ?? 0) + 1)
  }
  if ((totals.get("available") ?? 0) !== data.available) return fallback
  return (Object.keys(accountReasons) as (keyof typeof accountReasons)[]).map(state =>
    totals.has(state) && <span key={state} data-state={state}>{totals.get(state)} 个{accountReasons[state]}</span>
  )
}

export function KpiRow({ accounts }: { accounts: MainSiteAccountQuery }) {
  const counts = accounts.data
  const summary = useDashboardSummary()
  const recentChanges = useRateChanges(1, 100)

  const data = summary.data
  const total = data?.total_channels ?? 0
  const active = data?.active_channels ?? 0
  const failed = data?.failed_channels ?? 0
  const totalBalance = data?.total_balance ?? 0
  const todayTotalCost = data?.today_total_cost ?? 0
  const totalCost = data?.total_cost ?? 0
  const lowest = data?.lowest_balance ?? null

  const todayChangeCount = countTodayChanges(recentChanges.data?.items ?? [])

  const kpis: Kpi[] = [
    {
      label: "总余额",
      value: money(totalBalance),
      icon: DollarSign,
      footer: lowest ? (
        <span className="text-muted-foreground">
          {"最低："}
          <span className="font-medium text-foreground">{lowest.name}</span>
          {" "}
          <span className="text-warning">{money(lowest.balance)}</span>
        </span>
      ) : (
        <span className="text-muted-foreground">{"—"}</span>
      ),
    },
    {
      label: "今日总消费",
      value: money(todayTotalCost),
      icon: Wallet,
      footer: (
        <span className="text-muted-foreground">
          {todayTotalCost > 0 ? "按实际扣费统计" : "今日暂无消费"}
        </span>
      ),
    },
    {
      label: "累计消费",
      value: money(totalCost),
      icon: ChartNoAxesCombined,
      footer: (
        <span className="text-muted-foreground">
          {totalCost > 0 ? "全渠道累计实际扣费" : "暂无累计消费"}
        </span>
      ),
    },
    {
      label: "渠道状态",
      value: (
        <span>
          {active}
          <span className="mx-1 text-lg font-normal text-muted-foreground">{"/"}</span>
          <span className="text-lg font-normal text-muted-foreground">{total}</span>
        </span>
      ),
      icon: Activity,
      footer: (
        <span className="text-muted-foreground">
          <span className="text-success font-medium">{active} 健康</span>
          {failed > 0 ? (
            <>
              {" · "}
              <span className="text-danger font-medium">{failed} 失败</span>
            </>
          ) : null}
        </span>
      ),
    },
    {
      label: "今日倍率变动",
      value: (
        <span className={cn(todayChangeCount > 0 ? "text-danger" : "text-foreground")}>
          {todayChangeCount}
        </span>
      ),
      icon: ArrowUpRight,
      footer: (
        <span className="text-muted-foreground">
          {todayChangeCount > 0 ? `检测到 ${todayChangeCount} 次变动` : "今日无变动"}
        </span>
      ),
    },
  ]

  return (
    <ul className="hub-kpis u426-cd" aria-label="关键数据">
      <li className="u426-c account-count">
        <a href="#accountDetails" className="ux-kpi-label" title="查看 AstrBot 主站账号列表，统计范围为当前凭据可见的账号">
          <span className="u420-ic"><UsersRound aria-hidden="true" /></span>
          可用账号
        </a>
        <p className="u426-n" aria-live="polite" data-empty={counts?.available === 0 && counts.total > 0}>
          {counts ? <>{counts.available}<span> / {counts.total}</span></> : "—"}
        </p>
        <small aria-live="polite">{accountSummary(accounts)}</small>
      </li>
      {kpis.map((k) => (
        <li className="u426-c" key={k.label}>
          <div className="ux-kpi-label">
            <span className="u420-ic"><k.icon aria-hidden="true" /></span>
            {k.label}
          </div>
          <p className="u426-n">
            {typeof k.value === "string" ? <MetricNumber value={k.value} /> : k.value}
          </p>
          <small>{k.footer}</small>
        </li>
      ))}
    </ul>
  )
}

// Keep the real amount accessible and selectable. Only the visual digits roll.
function MetricNumber({ value }: { value: string }) {
  return (
    <>
      <span className="sr-only">{value}</span>
      <span aria-hidden="true" className="ux-digits">
        {Array.from(value, (char, i) => {
          if (!/[0-9]/.test(char)) return char
          const before = (Number(char) + 9) % 10
          return (
            <span className="u426-col" key={i}>
              <span key={char} data-before={before} style={{ animationDelay: `${i * 35}ms` }}>
                {char}
              </span>
            </span>
          )
        })}
      </span>
    </>
  )
}
