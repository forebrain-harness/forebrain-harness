/**
 * The one reading of an elapsed time the whole product uses: "42s", "9m 09s",
 * "8h 32m 48s". The engine reads it the same way (pkg/tool's
 * FormatWorkingElapsed), so the web and the terminal say the same thing about
 * the same run: an eight-and-a-half hour run reads "8h 32m 48s" everywhere,
 * never the compact "512m48s" that folded the hours away.
 */

/** One elapsed time in seconds, read the way every surface reads one. */
export function formatElapsedSeconds(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds))
  const hours = Math.floor(s / 3600)
  const minutes = Math.floor((s % 3600) / 60)
  const seconds = s % 60
  if (hours > 0) return `${hours}h ${pad2(minutes)}m ${pad2(seconds)}s`
  if (minutes > 0) return `${minutes}m ${pad2(seconds)}s`
  return `${seconds}s`
}

/** The same reading, from milliseconds. */
export function formatElapsedMs(durationMs: number): string {
  return formatElapsedSeconds(Math.floor(Math.max(0, durationMs) / 1000))
}

/**
 * A measured call's own duration: nothing under 100ms, a tenth of a second
 * below ten, whole seconds below a minute, and the canonical reading above it
 * — the engine's FormatCardDuration (pkg/tool/display_header.go), spelled the
 * same so both surfaces say "4.2s" and "8h 32m 48s" about the same work.
 */
export function formatToolDurationMs(durationMs: number): string {
  if (!(durationMs >= 100)) return ''
  const seconds = durationMs / 1000
  if (seconds >= 60) return formatElapsedMs(durationMs)
  if (seconds >= 10) return `${Math.floor(seconds)}s`
  return `${seconds.toFixed(1)}s`
}

function pad2(value: number): string {
  return String(value).padStart(2, '0')
}
