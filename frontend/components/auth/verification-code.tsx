import { useState } from "react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"

interface VerificationCodeProps {
  id: string
  code: string
  onChange: (code: string) => void
  disabled: boolean
  allowRecovery?: boolean
  autoFocus?: boolean
}

export function VerificationCode({ id, code, onChange, disabled, allowRecovery, autoFocus }: VerificationCodeProps) {
  const [recovery, setRecovery] = useState(false)
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-x-2">
        <Label htmlFor={id}>{recovery ? "一次性恢复码" : "6 位动态码"}</Label>
        {allowRecovery && (
          <Button
            type="button"
            variant="link"
            size="sm"
            className="px-0 text-xs"
            disabled={disabled}
            onClick={() => {
              setRecovery(!recovery)
              onChange("")
              document.getElementById(id)?.focus()
            }}
          >
            {recovery ? "改用动态码" : "使用恢复码"}
          </Button>
        )}
      </div>
      <Input
        id={id}
        name="code"
        className="font-mono tracking-widest"
        autoComplete="one-time-code"
        autoCapitalize="off"
        autoFocus={autoFocus}
        spellCheck={false}
        inputMode={recovery ? "text" : "numeric"}
        pattern={recovery ? undefined : "[0-9]{6}"}
        maxLength={64}
        value={code}
        onChange={(e) => {
          const input = e.target.value.replace(/\s+/g, "")
          if (recovery || /^[0-9]{0,6}$/.test(input)) onChange(input)
        }}
        required
        disabled={disabled}
      />
      {recovery && <p className="text-xs text-muted-foreground">请填写一条未使用的恢复码，每条只能使用一次。</p>}
    </div>
  )
}
