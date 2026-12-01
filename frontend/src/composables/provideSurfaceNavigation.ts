import { inject, provide, type InjectionKey } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { WorkspaceScope } from '@/lib/api'

/**
 * One open-outside-this-surface request's outcome: `opened` false says why, and
 * the reader gets one short sentence for any of them (the reason itself only
 * reaches the host's log). The VS Code extension's host writes the same three
 * fields on its side of the channel, because the two trees cannot import each
 * other.
 */
export type OpenExternalResult = { opened: boolean; reason?: 'empty' | 'scheme' | 'length' | 'failed' }

/**
 * One loaded workspace image's two addresses: `src` for `<img>` and `fileUri`
 * for opening it outside the surface. The VS Code host writes both on its side
 * of the channel, because the two trees cannot import each other.
 */
export type WorkspaceImageAnswer = { src: string; fileUri: string }

/**
 * Where a card's "open the page that owns this" goes.
 *
 * The web's conversation page answers with vue-router: another conversation
 * is a query on `/`, a settings page is `/settings?tab=…`. The VS Code panel
 * runs the same cards with no router instance at all, so its shell publishes
 * its own answers here and the cards inject them. One seam, one meaning per
 * errand — a card never learns which surface it is drawn on. A page a surface
 * cannot draw is asked about before the card offers it, and anything that has
 * to be seen outside the surface (an OAuth approval) goes out through
 * `openExternal`.
 */
export interface SurfaceNavigation {
  /** Another conversation, by id. */
  openConversation: (sessionId: string) => void
  /** A settings page: its tab, and the query that page reads. */
  openSettingsPage: (tab: string, query?: Record<string, string>) => void
  /** Whether this surface can show the page that tab names. */
  supportsSettingsPage: (tab: string) => boolean
  /** Opens a page the reader must see outside this surface. */
  openExternal: (url: string) => Promise<OpenExternalResult>
  /**
   * Loads one workspace image for `<img src>` and for opening it; absent when
   * the surface cannot reach the workspace itself. The web page leaves it out —
   * its own raw URL is the image — and the card keeps drawing that URL.
   */
  loadWorkspaceImage?: (path: string, scope: WorkspaceScope) => Promise<WorkspaceImageAnswer>
}

/** Exported for the harnesses that mount one card under a surface's answers. */
export const SurfaceNavigationKey: InjectionKey<SurfaceNavigation> = Symbol('forebrain-surface-navigation')

/** Publishes this surface's answers to its subtree. */
export function provideSurfaceNavigation(navigation: SurfaceNavigation): SurfaceNavigation {
  provide(SurfaceNavigationKey, navigation)
  return navigation
}

/**
 * The navigation a card calls. Where a surface published its own, that is the
 * answer; otherwise the router's — the web page's own pushes, unchanged.
 * The router is only asked for when it is the answer, so a surface without one
 * never injects a key nothing provides.
 */
export function useSurfaceNavigation(): SurfaceNavigation {
  const provided = inject(SurfaceNavigationKey, null)
  if (provided) return provided
  const router = useRouter()
  const route = useRoute()
  return {
    openConversation(sessionId: string) {
      void router.push({ path: '/', query: { ...route.query, session: sessionId } })
    },
    openSettingsPage(tab: string, query?: Record<string, string>) {
      void router.push({ path: '/settings', query: { tab, ...query } })
    },
    // The web draws every settings page it has a tab for.
    supportsSettingsPage: () => true,
    openExternal(url: string): Promise<OpenExternalResult> {
      window.open(url, '_blank', 'noopener')
      return Promise.resolve({ opened: true })
    },
  }
}