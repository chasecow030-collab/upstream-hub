"use client"

import { useEffect, useState, type FormEvent } from "react"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Button } from "@/components/ui/button"
import { VerificationCode } from "@/components/auth/verification-code"
import { useAuth } from "@/lib/auth-context"
import { useAppVersion } from "@/lib/queries"
import type { ApiError } from "@/lib/api"

export function LoginPage() {
  const { login } = useAuth()
  const appVersion = useAppVersion()
  const [username, setUsername] = useState("")
  const [password, setPassword] = useState("")
  const [challenge, setChallenge] = useState(false)
  const [code, setCode] = useState("")
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const appTitle = appVersion.data?.title?.trim() || "Upstream-hub"

  useEffect(() => {
    document.title = appTitle
  }, [appTitle])

  function resetChallenge() {
    setPassword("")
    setCode("")
    setChallenge(false)
    setError(null)
  }

  useEffect(() => {
    if (!challenge) return
    const timer = window.setTimeout(() => {
      resetChallenge()
      setError("验证超时，请重新输入密码")
    }, 5 * 60 * 1000)
    return () => window.clearTimeout(timer)
  }, [challenge])

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    setError(null)
    setSubmitting(true)
    try {
      const result = await login(username.trim(), password, challenge ? code : undefined)
      if (result === "challenge") {
        setChallenge(true)
        setCode("")
        if (challenge) setError("验证未通过，请重新输入动态码或恢复码")
      }
    } catch (err) {
      const e = err as ApiError
      setCode("")
      if (e.status === 429) {
        setError("尝试次数过多，请稍后再试，最多等待 10 分钟")
      } else if (e.status === 401 || e.status === 400) {
        setError(challenge ? "验证失败，请使用最新动态码或未使用的恢复码" : "账号或密码错误")
      } else {
        setError("暂时无法登录，请稍后重试")
      }
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-background px-4">
      <Card className="w-full max-w-sm">
        <CardHeader className="space-y-1.5">
          <CardTitle className="hub-login-title text-2xl">
            <span className="hub-symbol" aria-hidden="true" />
            {appTitle}
          </CardTitle>
          <CardDescription>
            {challenge ? "双重认证 · 请打开身份验证器完成登录。" : "登录后台，监控渠道余额和倍率。"}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={handleSubmit} className="space-y-4">
            {challenge ? (
              <VerificationCode
                id="login-code"
                code={code}
                onChange={(value) => {
                  setCode(value)
                  setError(null)
                }}
                disabled={submitting}
                allowRecovery
                autoFocus
              />
            ) : (
              <>
                <div className="space-y-2">
                  <Label htmlFor="username">账号</Label>
                  <Input
                    id="username"
                    name="username"
                    autoComplete="username"
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    required
                    disabled={submitting}
                  />
                </div>
                <div className="space-y-2">
                  <Label htmlFor="password">密码</Label>
                  <Input
                    id="password"
                    name="password"
                    type="password"
                    autoComplete="current-password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    required
                    disabled={submitting}
                  />
                </div>
              </>
            )}
            {error ? (
              <p className="text-sm text-destructive" role="alert">
                {error}
              </p>
            ) : null}
            <Button type="submit" className="w-full" disabled={submitting}>
              {submitting ? "登录中…" : challenge ? "验证并登录" : "登录"}
            </Button>
            {challenge && (
              <Button type="button" variant="ghost" className="w-full" onClick={resetChallenge} disabled={submitting}>
                返回账号登录
              </Button>
            )}
          </form>
        </CardContent>
      </Card>
    </div>
  )
}
