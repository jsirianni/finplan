import { defineConfig } from '@playwright/test'

export default defineConfig({
  grep: /@smoke\b/,
  projects: [
    { name: 'firefox', use: { browserName: 'firefox' } },
    { name: 'webkit', use: { browserName: 'webkit' } }
  ]
})
