import { createContext, useMemo, useState, type ReactNode } from 'react'
import type { SidebarData } from '../pages/uiTypes'

/**
 * The latest sidebar counts. Each loaded /v1/ui/* view publishes its Sidebar here, so every
 * AppShell (on any route, including a direct visit) renders the current project and Outbox counts.
 */
export interface SidebarContextValue {
  sidebar: SidebarData | null
  publish: (sidebar: SidebarData | null) => void
}

export const SidebarContext = createContext<SidebarContextValue | null>(null)

export function SidebarProvider({ children }: { children: ReactNode }) {
  const [sidebar, setSidebar] = useState<SidebarData | null>(null)
  const value = useMemo(() => ({ sidebar, publish: setSidebar }), [sidebar])
  return <SidebarContext.Provider value={value}>{children}</SidebarContext.Provider>
}
