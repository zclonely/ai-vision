import { useId, useState } from "react"
import { useTranslation } from "react-i18next"
import { Check, Copy } from "lucide-react"

import type { CollectorVersionChange } from "@/agents/lib/useOnboardingCatalog"
import { Button } from "@/components/ui/button"
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover"
import { writeClipboardText } from "@/lib/clipboard"

const checkCommand = "aiv agent check-update codex"

export function CollectorUpdateNotice({
  change,
  onDismiss,
}: {
  change: CollectorVersionChange
  onDismiss: () => void
}) {
  const { t } = useTranslation()
  const titleId = useId()
  const descriptionId = useId()
  const [copyState, setCopyState] = useState<"idle" | "copied" | "error">(
    "idle"
  )
  async function copyCommand() {
    try {
      await writeClipboardText(checkCommand)
      setCopyState("copied")
    } catch {
      setCopyState("error")
    }
  }
  const CopyIcon = copyState === "copied" ? Check : Copy

  return (
    <Popover onOpenChange={() => setCopyState("idle")}>
      <PopoverTrigger asChild>
        <button
          type="button"
          className="cursor-pointer rounded-full bg-blue-50 px-2 py-0.5 text-start text-xs font-medium text-blue-700 hover:underline focus-visible:outline-2 focus-visible:outline-ring dark:bg-blue-950 dark:text-blue-200"
        >
          {t("agentAccess.collectorUpdateAvailable")}
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        sideOffset={6}
        collisionPadding={12}
        aria-labelledby={titleId}
        aria-describedby={descriptionId}
        className="w-80 max-w-[calc(100vw-24px)] gap-3 rounded-xl"
      >
        <PopoverTitle id={titleId}>
          {t("agentAccess.collectorVersionChange", { ...change })}
        </PopoverTitle>
        <PopoverDescription id={descriptionId}>
          {t("agentAccess.collectorLocalCheck")}
        </PopoverDescription>
        <code className="rounded-md bg-muted px-2.5 py-2 text-xs select-all">
          {checkCommand}
        </code>
        <div className="flex flex-wrap justify-between gap-2">
          <Button variant="outline" size="sm" onClick={copyCommand}>
            <CopyIcon aria-hidden="true" />
            <span aria-live="polite">
              {t(
                copyState === "copied"
                  ? "common.copied"
                  : "agentAccess.copyCommand"
              )}
            </span>
          </Button>
          <Button variant="ghost" size="sm" onClick={onDismiss}>
            {t("agentAccess.collectorDismissNotice")}
          </Button>
        </div>
        {copyState === "error" && <p role="alert">{t("common.copyFailed")}</p>}
      </PopoverContent>
    </Popover>
  )
}
