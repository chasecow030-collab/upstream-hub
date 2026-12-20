import { useEffect, useRef, useState } from "react"
import { Button } from "@/components/ui/button"
import { apiFetch, type ApiError } from "@/lib/api"

type Turnstile = {
  render(container: HTMLElement, options: Record<string, unknown>): string
  remove(id: string): void
}

function turnstile() {
  return (window as Window & { turnstile?: Turnstile }).turnstile
}

let pending: Promise<Turnstile> | undefined

// Load the official widget only after the operator requests a sign-in.
function loadWidget(): Promise<Turnstile> {
  const api = turnstile()
  if (api) return Promise.resolve(api)
  if (pending) return pending
  pending = new Promise<Turnstile>((resolve, reject) => {
    const script = document.createElement("script")
    const fail = () => {
      window.clearTimeout(timer)
      script.remove()
      pending = undefined
      reject(new Error("Turnstile unavailable"))
    }
    const timer = window.setTimeout(fail, 15000)
    script.src = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit"
    script.async = true
    script.onerror = fail
    script.onload = () => {
      window.clearTimeout(timer)
      const loaded = turnstile()
      if (loaded) resolve(loaded)
      else fail()
    }
    document.head.appendChild(script)
  })
  return pending
}

function widgetMessage(code: string) {
  switch (String(code)) {
    case "110200": return "当前 Hub 域名未获 Turnstile 授权，无法在此完成验证（110200）。"
    case "110100":
    case "110110":
    case "400020": return "主站的 Turnstile 站点密钥无效。"
    case "400070": return "主站的 Turnstile 站点密钥已停用。"
    case "110600":
    case "110620": return "验证超时，请重新验证。"
    default: return "无法完成 Cloudflare 验证，请检查网络和浏览器拦截设置。"
  }
}

function loginMessage(reason: unknown) {
  const error = reason as ApiError | undefined
  if (error?.status === 401 || error?.status === 403) return "请先重新登录 Hub。"
  if (error?.status === 400) return "验证结果无效，请重新验证。"
  switch ((error?.body as { code?: string } | undefined)?.code) {
    case "verification_failed": return "主站未通过本次人机验证，请重新验证。"
    case "invalid_credentials": return "请检查 Hub 配置的主站普通账号邮箱和密码。"
    case "second_factor": return "主站要求二次验证，Hub 暂不支持此登录方式。"
    case "rate_limited": return "主站登录次数过多，请稍后再试。"
    case "login_failed": return "主站登录失败，请检查普通账号的登录要求。"
    default: return "未能确认登录结果，请检查网络后再试。"
  }
}

export function MainSiteVerification({ siteKey, onVerified }: { siteKey: string; onVerified: () => void }) {
  const host = useRef<HTMLDivElement>(null)
  const [stage, setStage] = useState<"idle" | "loading" | "waiting" | "sending">("idle")
  const [error, setError] = useState("")
  const active = stage !== "idle"

  useEffect(() => {
    const container = host.current
    if (!active || !container) return
    const controller = new AbortController()
    const { signal } = controller
    let consumed = false
    let remove: (() => void) | undefined
    let timer: number | undefined

    function fail(message: string) {
      if (signal.aborted) return
      controller.abort()
      setError(message)
      setStage("idle")
    }

    async function submit(token: string) {
      if (signal.aborted || consumed) return
      consumed = true
      setStage("sending")
      timer = window.setTimeout(() => fail("登录超时，请稍后再试。"), 30000)
      try {
        const result = await apiFetch<{ ok: boolean }>("/main-site/verify", {
          method: "POST", redirect: "error", signal, body: JSON.stringify({ turnstile_token: token }),
        })
        if (result?.ok !== true) return fail("未能确认登录结果，请稍后再试。")
      } catch (reason) {
        return fail(loginMessage(reason))
      } finally {
        window.clearTimeout(timer)
      }
      if (signal.aborted) return
      setStage("idle")
      onVerified()
    }

    loadWidget().then(api => {
      if (signal.aborted) return
      setStage("waiting")
      const id = api.render(container, {
        sitekey: siteKey,
        size: container.clientWidth < 300 ? "compact" : "normal",
        retry: "never",
        "refresh-expired": "never",
        "refresh-timeout": "never",
        "response-field": false,
        callback: submit,
        "expired-callback": () => { if (!consumed) fail("验证已过期，请重新验证。") },
        "timeout-callback": () => { if (!consumed) fail("验证超时，请重新验证。") },
        "error-callback": (code: string) => {
          if (!consumed) fail(widgetMessage(code))
          return true
        },
      })
      remove = () => api.remove(id)
    }).catch(() => fail("无法加载 Cloudflare 验证，请检查网络和浏览器拦截设置。"))

    return () => {
      controller.abort()
      window.clearTimeout(timer)
      remove?.()
    }
  }, [active, siteKey, onVerified])

  return <div className="flex min-w-0 flex-wrap items-center justify-center gap-2">
    {error && <span role="alert" className="text-sm text-destructive">{error}</span>}
    {active ? <>
      <div ref={host} className="flex w-full min-w-0 justify-center" />
      <span role="status" className="text-sm text-muted-foreground">
        {stage === "loading" ? "正在加载验证…" : stage === "sending" ? "正在登录主站…" : "请完成 Cloudflare 验证"}
      </span>
      {stage !== "sending" && <Button type="button" size="sm" variant="ghost" onClick={() => setStage("idle")}>取消</Button>}
    </> : <Button type="button" size="sm" variant="outline" onClick={() => {
      setError("")
      setStage("loading")
    }}>{error ? "重新验证" : "验证登录"}</Button>}
  </div>
}
