import type { Preview } from '@storybook/react-vite'
import '../src/design-system/tokens.css'
/** Operator viewport presets (also documented in DESIGN.md §7). */
const VIEWPORTS = {
  desktop1280: { label: '1280×800', width: 1280, height: 800 },
  desktop1440: { label: '1440×900', width: 1440, height: 900 },
  desktop1920: { label: '1920×1080', width: 1920, height: 1080 },
  mobile390: { label: '390×844', width: 390, height: 844 },
} as const

/**
 * Storybook built-in viewport options. Storybook resizes the real preview iframe to these
 * sizes, so CSS media queries see the preset width (not the width of a wrapper).
 */
const VIEWPORT_OPTIONS = {
  desktop1280: {
    name: VIEWPORTS.desktop1280.label,
    styles: { width: '1280px', height: '800px' },
    type: 'desktop',
  },
  desktop1440: {
    name: VIEWPORTS.desktop1440.label,
    styles: { width: '1440px', height: '900px' },
    type: 'desktop',
  },
  desktop1920: {
    name: VIEWPORTS.desktop1920.label,
    styles: { width: '1920px', height: '1080px' },
    type: 'desktop',
  },
  mobile390: {
    name: VIEWPORTS.mobile390.label,
    styles: { width: '390px', height: '844px' },
    type: 'mobile',
  },
} as const

const preview: Preview = {
  initialGlobals: {
    theme: 'dark',
    viewport: 'desktop1440',
  },
  globalTypes: {
    theme: {
      description: 'Dark / Light theme',
      toolbar: {
        title: 'Theme',
        icon: 'mirror',
        items: [
          { value: 'dark', title: 'Dark' },
          { value: 'light', title: 'Light' },
        ],
        dynamicTitle: true,
      },
    },
  },
  decorators: [
    (Story, context) => {
      // Scope the theme to this frame only; components inherit it via [data-theme].
      const theme = context.globals.theme === 'light' ? 'light' : 'dark'
      return (
        <div data-theme={theme} className="ds-frame">
          <Story />
        </div>
      )
    },
  ],
  parameters: {
    layout: 'fullscreen',
    // Built-in viewport tool: resizes the preview iframe itself (real media queries).
    viewport: { options: VIEWPORT_OPTIONS },
    controls: { matchers: { color: /(background|color)$/i } },
  },
}

export default preview
