import { defineConfig, mergeConfig } from 'vitest/config'
import viteConfig from './vite.config.ts'

// Profiles time real renders, so they run only on request: npm run profile.
const profile = (process.env.REVIEWRABBIT_PROFILE ?? process.env.REVIEWHATCH_PROFILE) === '1'

export default mergeConfig(viteConfig, defineConfig({
  test: {
    include: profile ? ['test/**/*.profile.tsx'] : ['test/**/*.test.{ts,tsx}'],
    environment: 'node',
    restoreMocks: true,
    unstubGlobals: true,
  },
}))
