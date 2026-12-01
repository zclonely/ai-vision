import { useQuery } from "@tanstack/react-query"

export interface CollectorVersionChange {
  previous: string
  current: string
}

interface CatalogAgent {
  key?: string
  version?: string
  version_change?: CollectorVersionChange
}

const stableVersion = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/

function isStableVersion(value: unknown): value is string {
  return (
    typeof value === "string" &&
    value.length <= 64 &&
    stableVersion.exec(value)?.[0] === value
  )
}

function codexVersionChange(agents?: CatalogAgent[]) {
  const codex = Array.isArray(agents)
    ? agents.find((agent) => agent?.key === "codex")
    : undefined
  const change = codex?.version_change
  if (
    !change ||
    change.current !== codex?.version ||
    !isStableVersion(change.current) ||
    !isStableVersion(change.previous)
  )
    return undefined

  const current = change.current.split(".").map(BigInt)
  const previous = change.previous.split(".").map(BigInt)
  const index = current.findIndex((part, i) => part !== previous[i])
  if (index >= 0 && current[index] > previous[index])
    return { previous: change.previous, current: change.current }
}

export function useOnboardingCatalog(enabled = true) {
  return useQuery({
    queryKey: ["onboarding-public-catalog"],
    queryFn: async ({ signal }) => {
      const response = await fetch("/api/public/onboarding/catalog.json", {
        credentials: "omit",
        signal,
      })
      if (!response.ok) throw new Error("Onboarding catalog unavailable")
      const catalog: {
        code: number
        data?: { cdn_base?: string; agents?: CatalogAgent[] }
      } = await response.json()
      if (catalog.code !== 0 || !catalog.data)
        throw new Error("Onboarding catalog unavailable")
      return {
        deploymentUrl: catalog.data.cdn_base,
        codexVersionChange: codexVersionChange(catalog.data.agents),
      }
    },
    enabled,
    staleTime: 5 * 60_000,
    retry: false,
  })
}
