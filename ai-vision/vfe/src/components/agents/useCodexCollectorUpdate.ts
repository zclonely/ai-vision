import { useSyncExternalStore } from "react"

import type { CollectorVersionChange } from "@/agents/lib/useOnboardingCatalog"

const changeEvent = "aivision:collector-notice-dismissed"
const sessionDismissals = new Set<string>()

function subscribe(listener: () => void) {
  window.addEventListener(changeEvent, listener)
  window.addEventListener("storage", listener)
  return () => {
    window.removeEventListener(changeEvent, listener)
    window.removeEventListener("storage", listener)
  }
}

function isDismissed(key: string) {
  if (!key) return false
  if (sessionDismissals.has(key)) return true
  try {
    return localStorage.getItem(key) === "1"
  } catch {
    return false
  }
}

export function useCodexCollectorUpdate(
  change: CollectorVersionChange | undefined,
  userUuid: string | undefined,
  spaceId: string
) {
  const scopeKey =
    change && userUuid && spaceId
      ? `aivision:collector-update:${userUuid}:${spaceId}:codex:${change.current}`
      : ""
  const dismissed = useSyncExternalStore(
    subscribe,
    () => isDismissed(scopeKey),
    () => false
  )
  if (!change || !scopeKey || dismissed) return undefined

  return {
    change,
    scopeKey,
    dismiss() {
      try {
        localStorage.setItem(scopeKey, "1")
      } catch {
        // Keep the preference on route and account changes for this visit.
        sessionDismissals.add(scopeKey)
      }
      window.dispatchEvent(new Event(changeEvent))
    },
  }
}
