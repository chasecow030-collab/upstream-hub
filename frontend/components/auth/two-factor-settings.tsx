import { useEffect, useRef, useState, type FormEvent } from "react"
import QRCode from "qrcode"
import { toast } from "sonner"
import { VerificationCode } from "@/components/auth/verification-code"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { apiFetch, setToken, type ApiError } from "@/lib/api"
import { useAuth } from "@/lib/auth-context"

interface SecurityStatus {
  enabled: boolean
  remaining: number
  events: { at: string; ip: string; result: string }[]
}

interface Setup {
  uri: string
  secret: string
}

interface Session {
  token: string
  recovery_codes?: string[]
}

interface SettingsProps {
  loginEnabled: boolean
  onEnabledChange: (enabled: boolean) => void
}

export function TwoFactorSettings({ loginEnabled, onEnabledChange }: SettingsProps) {
  const { authDisabled } = useAuth()
  const [status, setStatus] = useState<SecurityStatus | null>(null)
  const [failed, setFailed] = useState(false)
  const [reload, setReload] = useState(0)
  const [open, setOpen] = useState(false)

  useEffect(() => {
    if (authDisabled) return
    const controller = new AbortController()
    setFailed(false)
    apiFetch<SecurityStatus>("/auth/2fa", { signal: controller.signal, cache: "no-store" })
      .then((data) => {
        if (controller.signal.aborted) return
        setStatus(data)
        onEnabledChange(data.enabled)
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true)
      })
    return () => controller.abort()
  }, [authDisabled, onEnabledChange, reload])

  return (
    <div className="mt-5 space-y-3 border-t pt-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2 text-sm font-medium">
          双重认证
          {status && (
            <Badge variant={status.enabled ? "default" : "outline"}>
              {status.enabled ? "已开启" : "未开启"}
            </Badge>
          )}
        </div>
        {status && (status.enabled || loginEnabled) && (
          <Button
            id="two-factor-toggle"
            size="sm"
            variant={status.enabled ? "outline" : "default"}
            onClick={() => setOpen(true)}
          >
            {status.enabled ? "关闭双重认证" : "开启双重认证"}
          </Button>
        )}
      </div>
      <p className="text-xs leading-5 text-muted-foreground">
        {status?.enabled
          ? `后台登录需要密码和动态码。剩余 ${status.remaining} 条一次性恢复码。`
          : authDisabled || !loginEnabled
            ? "请先开启登录鉴权，保存并应用配置后重新登录。"
            : "使用身份验证器保护 Hub 后台。验证成功后立即生效，无需再保存配置。"}
      </p>
      {failed && (
        <div className="flex items-center gap-2 text-xs" role="alert">
          无法读取双重认证状态
          <Button size="sm" variant="link" onClick={() => setReload((n) => n + 1)}>重试</Button>
        </div>
      )}
      {!!status?.events?.length && (
        <details className="text-xs">
          <summary className="cursor-pointer text-muted-foreground">最近登录与安全记录</summary>
          <ul className="mt-2 max-h-56 divide-y overflow-y-auto">
            {status.events.map(({ at, ip, result }, index) => (
              <li key={index} className="flex flex-wrap justify-between gap-x-3 gap-y-1 py-2">
                <span>{result}</span>
                <time dateTime={at}>{new Date(at).toLocaleString("zh-CN")}</time>
                <span className="w-full break-all font-mono text-muted-foreground">{ip}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
      {open && status && (
        <TwoFactorDialog
          disable={status.enabled}
          onClose={() => {
            setOpen(false)
            setReload((n) => n + 1)
          }}
        />
      )}
    </div>
  )
}

function SetupKey({ setup }: { setup: Setup }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (!canvas.current) return
    void QRCode.toCanvas(canvas.current, setup.uri, { width: 208, margin: 4 })
      .catch(() => setFailed(true))
  }, [setup])
  return (
    <div className="space-y-3">
      {!failed && <canvas ref={canvas} className="mx-auto rounded-lg" aria-label="身份验证器绑定二维码" />}
      <details open={failed || undefined} className="text-xs">
        <summary className="cursor-pointer">{failed ? "二维码生成失败，请手动输入密钥" : "无法扫码？查看手动绑定密钥"}</summary>
        <code className="mt-2 block select-all break-all rounded-md bg-muted p-3 text-sm">{setup.secret}</code>
      </details>
    </div>
  )
}

function TwoFactorDialog({ disable, onClose }: { disable: boolean; onClose: () => void }) {
  const [password, setPassword] = useState("")
  const [code, setCode] = useState("")
  const [setup, setSetup] = useState<Setup | null>(null)
  const [codes, setCodes] = useState<string[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")

  useEffect(() => {
    if (codes) return
    const timer = window.setTimeout(() => {
      setPassword("")
      setCode("")
      setSetup(null)
      setError("验证已超时，请重新输入管理员密码")
    }, 10 * 60 * 1000)
    return () => window.clearTimeout(timer)
  }, [setup, codes])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || codes) return
    setBusy(true)
    setError("")
    try {
      if (!disable && !setup) {
        const data = await apiFetch<Setup>("/auth/2fa/setup", {
          method: "POST", body: JSON.stringify({ password }), cache: "no-store",
        })
        if (!data?.uri || !data.secret) throw new Error()
        setSetup(data)
        return
      }
      const data = await apiFetch<Session>(disable ? "/auth/2fa/disable" : "/auth/2fa/enable", {
        method: "POST", body: JSON.stringify({ password, code }), cache: "no-store",
      })
      if (!data?.token) throw new Error()
      setToken(data.token)
      setPassword("")
      setSetup(null)
      if (disable) {
        toast.success("已关闭双重认证")
        onClose()
      } else if (data.recovery_codes?.length) {
        setCodes(data.recovery_codes)
      } else {
        toast.error("已开启双重认证，但未收到恢复码。请保留验证器并重新绑定。")
        onClose()
      }
    } catch (err) {
      const e = err as ApiError
      setError(e.status === 429 ? "尝试次数过多，请稍后再试，最多等待 10 分钟"
        : e.status === 400 ? e.message : "操作失败，请关闭弹窗并重新确认双重认证状态")
    } finally {
      setCode("")
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(value) => { if (!value && !busy && !codes) onClose() }}>
      <DialogContent showCloseButton={!busy && !codes} className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{codes ? "请保存一次性恢复码" : disable ? "关闭双重认证" : "开启双重认证"}</DialogTitle>
          <DialogDescription className="leading-6">
            {codes ? "双重认证已开启。恢复码仅显示这一次，请妥善备份。无法使用验证器时，可配合密码登录，每条限用一次。"
              : disable ? "请输入当前管理员密码和动态码或恢复码。关闭后，原验证器和所有恢复码将失效。"
                : setup ? "请在 10 分钟内用身份验证器扫描二维码，再输入动态码。请勿分享二维码或密钥。"
                  : "请先验证当前 Hub 管理员密码，再绑定身份验证器。"}
          </DialogDescription>
        </DialogHeader>
        {codes ? (
          <>
            <div id="recovery-codes" className="grid select-all gap-2 rounded-lg bg-muted p-3 text-center font-mono text-xs sm:grid-cols-2">
              {codes.map((item, index) => <code key={index}>{item}</code>)}
            </div>
            <DialogFooter>
              <Button type="button" onClick={onClose}>我已备份恢复码</Button>
            </DialogFooter>
          </>
        ) : (
          <form onSubmit={submit} className="space-y-4">
            {setup ? <SetupKey setup={setup} /> : (
              <div className="space-y-2">
                <Label htmlFor="two-factor-password">当前管理员密码</Label>
                <Input
                  id="two-factor-password"
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  disabled={busy}
                  required
                />
              </div>
            )}
            {(setup || disable) && (
              <VerificationCode
                id="two-factor-code"
                code={code}
                onChange={setCode}
                disabled={busy}
                allowRecovery={disable}
              />
            )}
            {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
            <DialogFooter>
              <Button type="button" variant="outline" disabled={busy} onClick={onClose}>取消</Button>
              <Button type="submit" variant={disable ? "destructive" : "default"} disabled={busy}>
                {busy ? "验证中…" : disable ? "确认关闭" : setup ? "验证并开启" : "下一步"}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
