import type { MainSiteAccount } from "@/lib/api-types"

export const accountReasons = {
  limited: "限流中",
  overloaded: "过载",
  temporary: "临时停调",
  paused: "已暂停",
  error: "异常",
  unavailable: "其他不可用",
} satisfies Record<Exclude<MainSiteAccount["state"], "available">, string>
