import type { CaptchaProviderType } from "@/lib/api-types"

export const captchaLabels: Record<CaptchaProviderType, string> = {
  "2captcha": "2Captcha",
  capsolver: "CapSolver",
  anticaptcha: "AntiCaptcha",
  yescaptcha: "YesCaptcha",
  capmonster: "CapMonster Cloud",
}
