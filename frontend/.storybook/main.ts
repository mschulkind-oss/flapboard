import type { StorybookConfig } from '@storybook/react-vite'
import { mergeConfig } from 'vite'

const config: StorybookConfig = {
  stories: ['../src/**/*.stories.@(ts|tsx)'],
  framework: {
    name: '@storybook/react-vite',
    options: {},
  },
  async viteFinal(cfg) {
    // The Storybook runtime itself is large; the advisory is noise for this workbench.
    return mergeConfig(cfg, {
      cacheDir: '.tmp/storybook-vite',
      build: { chunkSizeWarningLimit: 2000 },
    })
  },
}

export default config
