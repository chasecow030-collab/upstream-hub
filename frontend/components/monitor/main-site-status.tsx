/* Lucian UX/UI Prompt #238 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#238 */
import { useEffect, useId, useRef, useState, type PointerEvent } from "react"
import "./main-site-status.css"

export const states = ["健康", "警告", "异常", "无数据"] as const
type Health = typeof states[number]
type Period = { start?: string; availability: number | null; reasons?: string[] }
export type Group = {
  id?: string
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
  periods?: Period[]
}

export const percent = (n: number | null) => n === null ? "无数据" : (n * 100).toFixed(1) + "%"
const time = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23",
})

function timeLabel(start: string | undefined, index: number) {
  return start ? time.format(new Date(start)) : "第 " + (index + 1) + " 时段"
}

function details(state: Health, period?: Period) {
  const rate = period?.availability
  const reason = period?.reasons?.join("、") || state
  return reason + (rate == null ? "" : " · 可用率 " + (rate * 100).toFixed(2) + "%")
}

export function GroupStatus({ group: g, row }: { group: Group; row: number }) {
  const id = useId()
  const root = useRef<HTMLElement>(null)
  const [open, setOpen] = useState(false)
  const [entered, setEntered] = useState(false)
  const [selected, setSelected] = useState<number | null>(null)
  useEffect(() => {
    const el = root.current
    if (!el || !("IntersectionObserver" in window) || window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      setEntered(true)
      return
    }
    let frame = 0
    const io = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) {
        io.disconnect()
        frame = requestAnimationFrame(() => setEntered(true))
      }
    })
    io.observe(el)
    return () => { io.disconnect(); cancelAnimationFrame(frame) }
  }, [])

  const bars = Array.from({ length: 30 }, (_, i) => {
    const index = g.history.length - 30 + i
    const period = g.periods?.[index]
    const state = g.history[index] ?? "无数据"
    return { state, label: timeLabel(period?.start, i), detail: details(state, period) }
  })
  const events = bars.filter(b => b.state === "警告" || b.state === "异常").reverse()
  const observed = bars.filter(b => b.state !== "无数据").length
  const current = selected ?? 29
  const active = bars[current]
  const show = (e: PointerEvent<HTMLDivElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    setSelected(Math.max(0, Math.min(29, Math.floor((e.clientX - r.left) / r.width * 30))))
  }

  return <article ref={root} className={"u238-it" + (open ? " is-open" : "") + (entered ? " is-in" : "")}>
    <div className="u238-tp">
      <button type="button" className="u238-nm" aria-controls={id} aria-expanded={open} onClick={() => setOpen(o => !o)}>
        <svg viewBox="0 0 9 9" aria-hidden="true"><path d="M3 1.5l3 3-3 3" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" /></svg>
        <span>{g.name}</span>
      </button>
      <span className="u238-platform">{g.platform}</span>
      <span className="monitor-chip">{g.rate}×</span>
      {g.peak !== null && <span className="monitor-chip">高峰 {g.peak}×</span>}
      {g.markup !== null && <span className="monitor-chip">动态 +{g.markup}×</span>}
      <span className="reason-state" data-state={g.health}>{g.health}</span>
      <em>可用率 {percent(g.availability)}</em>
    </div>
    <div className="u238-bar" role="slider" tabIndex={0} aria-label={g.name + " 最近 30 个时段"}
      aria-valuemin={1} aria-valuemax={30} aria-valuenow={current + 1} aria-valuetext={active.label + " · " + active.detail}
      onFocus={() => setSelected(i => i ?? 29)} onBlur={() => setSelected(null)}
      onPointerDown={e => { e.currentTarget.focus({ preventScroll: true }); show(e) }}
      onPointerMove={show} onPointerOver={show}
      onPointerLeave={e => { if (e.pointerType !== "touch") setSelected(null) }}
      onKeyDown={e => {
        switch (e.key) {
          case "ArrowLeft": case "ArrowDown": setSelected(Math.max(0, current - 1)); break
          case "ArrowRight": case "ArrowUp": setSelected(Math.min(29, current + 1)); break
          case "Home": setSelected(0); break
          case "End": setSelected(29); break
          case "Escape": setSelected(null); break
          default: return
        }
        e.preventDefault()
      }}>
      {bars.map((bar, i) => <i key={i} aria-hidden="true" data-state={bar.state}
        className={selected !== null && selected !== i ? "is-hl" : ""}
        style={{ transitionDelay: (i * .018 + Math.min(row, 5) * .06) + "s, 0s" }} />)}
      <div role="tooltip" aria-hidden={selected === null} className={"u238-tt" + (selected === null ? "" : " is-on")}
        style={{ left: "clamp(min(50%, 105px), " + ((current + .5) / 30 * 100) + "%, max(50%, 100% - 105px))" }}>
        <b>{active.label}</b><span>{active.detail}</span>
      </div>
    </div>
    <div className="u238-ax">
      <span>{g.periods?.length === 30 && g.periods[0]?.start ? bars[0].label : "较早时段"}</span>
      <span>首 token 延迟 {g.latency === null ? "无数据" : Math.round(g.latency) + " ms"} · 缓存率 {percent(g.cache)}</span>
      <span>{g.periods?.at(-1)?.start ? bars[29].label : "最近时段"}</span>
    </div>
    <div className="u238-hx" id={id} aria-hidden={!open}><div>
      {events.map((event, i) => <p key={i}><i data-state={event.state} aria-hidden="true" />
        <span>{event.label} · {event.detail}</span></p>)}
      {!events.length && <p><i data-state={observed ? "健康" : "无数据"} aria-hidden="true" />
        <span>{observed ? "有数据的 " + observed + " 个时段均无警告或异常" : "暂无可用的时段记录"}</span></p>}
    </div></div>
  </article>
}
