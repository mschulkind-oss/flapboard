import { createContext, useCallback, useMemo, useState, type ReactNode } from 'react'
import type { LiveStatus } from '../api/sseProtocol'
import type { SidebarData } from '../pages/uiTypes'

/** Station header indicators shared across every route. */
export interface SharedStationState {
  dev?: boolean
  readOnly?: boolean
  humanAuth?: string
  live?: LiveStatus
}

/**
 * The latest sidebar counts and station indicators. Each loaded /v1/ui/* view publishes its
 * Sidebar and station flags here, so every AppShell (on any route, including a direct visit)
 * renders the current project counts, DEV/READ-ONLY badges, HumanAuth, and LIVE status.
 */
export interface SidebarContextValue {
  sidebar: SidebarData | null
  publish: (sidebar: SidebarData | null) => void
  station: SharedStationState | null
  publishStation: (station: Partial<SharedStationState>) => void
}

export const SidebarContext = createContext<SidebarContextValue | null>(null)

export function SidebarProvider({ children }: { children: ReactNode }) {
  const [sidebar, setSidebar] = useState<SidebarData | null>(null)
  const [station, setStation] = useState<SharedStationState | null>(null)
  const publishStation = useCallback((next: Partial<SharedStationState>) => {
    setStation((prev) => {
      const merged: SharedStationState = { ...prev, ...next }
      if (
        prev &&
        prev.dev === merged.dev &&
        prev.readOnly === merged.readOnly &&
        prev.humanAuth === merged.humanAuth &&
        prev.live === merged.live
      ) {
        return prev
      }
      return merged
    })
  }, [])
  const value = useMemo(
    () => ({ sidebar, publish: setSidebar, station, publishStation }),
    [sidebar, station, publishStation],
  )
  return <SidebarContext.Provider value={value}>{children}</SidebarContext.Provider>
}
