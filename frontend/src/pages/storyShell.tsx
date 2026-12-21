import type { Decorator } from '@storybook/react-vite'
import { MemoryRouter } from 'react-router-dom'
import { AppShell, type StationIndicators } from '../design-system/AppShell'
import { SidebarProvider } from '../design-system/SidebarContext'
import { FLEET_SIDEBAR } from './fleetStoryFixtures'
import { NAV_LINES } from './nav'
import type { SidebarData } from './uiTypes'

export interface WithAppShellOptions {
  /** Initial route for the MemoryRouter; defaults to `/`. */
  route?: string
  /** Sidebar counts; defaults to FLEET_SIDEBAR. `null` renders the NAV_LINES fallback. */
  sidebar?: SidebarData | null
  /** Station indicators; defaults to LIVE with the view's read-only flag. */
  station?: StationIndicators
}

/**
 * Storybook decorator that mounts a page story inside the real AppShell. The Storybook theme
 * toolbar (`globals.theme`) drives `initialTheme`, so `.ds-shell[data-theme]` follows the toolbar.
 * Pages render only their content here: AppShell supplies the single `<main>` landmark.
 *
 * Per-story overrides: `parameters.fullShell` (WithAppShellOptions). Stories that already mount
 * their own shell (TicketState) opt out with `parameters.ownShell: true`.
 */
export function withAppShell(defaults: WithAppShellOptions = {}): Decorator {
  return function WithAppShell(Story, context) {
    if (context.parameters?.ownShell) return <Story />
    const override = (context.parameters?.fullShell ?? {}) as WithAppShellOptions
    const options: WithAppShellOptions = { ...defaults, ...override }
    const args = context.args as { view?: { ReadOnly?: boolean } }
    const theme = context.globals?.theme === 'light' ? 'light' : 'dark'
    const sidebar = options.sidebar === undefined ? FLEET_SIDEBAR : options.sidebar
    const station: StationIndicators = options.station ?? {
      live: 'LIVE',
      readOnly: Boolean(args.view?.ReadOnly),
    }
    return (
      <SidebarProvider>
        <MemoryRouter initialEntries={[options.route ?? '/']}>
          <AppShell lines={NAV_LINES} sidebar={sidebar} station={station} initialTheme={theme}>
            <Story />
          </AppShell>
        </MemoryRouter>
      </SidebarProvider>
    )
  }
}
