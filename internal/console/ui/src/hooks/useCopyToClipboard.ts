import * as React from "react"

/** Shared "Copied" state for copy-to-clipboard buttons (plan v13 E16).
 *  Copying sets `copied` for two seconds; a second copy restarts the timer,
 *  and unmounting clears it so no timer outlives the component. */
export function useCopyToClipboard() {
  const [copied, setCopied] = React.useState(false)
  const timer = React.useRef<number | null>(null)

  React.useEffect(() => {
    return () => {
      if (timer.current !== null) window.clearTimeout(timer.current)
    }
  }, [])

  const copy = React.useCallback(async (text: string) => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(true)
      if (timer.current !== null) window.clearTimeout(timer.current)
      timer.current = window.setTimeout(() => setCopied(false), 2000)
      return true
    } catch {
      return false
    }
  }, [])

  return { copied, copy, setCopied }
}
