import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { test as base, expect } from '@playwright/test'

export { expect }

export const test = base.extend({
  ignoreHTTPSErrors: true,
  connectedApp: [false, { option: true }],
  url: async ({ server }, use) => use(server.url),
  ca: async ({ server }, use) => use(server.ca),
  server: [async ({ connectedApp }, use) => {
    const dir = await mkdtemp(join(tmpdir(), 'finplan-auth-'))
    const executable = join(dir, process.platform === 'win32' ? 'auth.exe' : 'auth')
    try {
      execFileSync('go', ['test', '-c', '-tags', 'browser', '-o', executable, './internal/web'],
        { cwd: join(import.meta.dirname, '..'), windowsHide: true, timeout: 90_000 })
      const ca = join(dir, 'ca.pem')
      const server = spawn(executable, ['-test.run=^TestAuthBrowserServer$'],
        { env: { ...process.env, FINPLAN_TEST_CA: ca, FINPLAN_TEST_MCP: connectedApp ? '1' : '0' },
          stdio: ['pipe', 'pipe', 'inherit'], windowsHide: true })
      const closed = new Promise(resolve => server.once('close', resolve))
      try {
        const lines = createInterface({ input: server.stdout })
        const output = lines[Symbol.asyncIterator]()
        const { value: url } = await output.next()
        expect(url).toMatch(/^https:\/\/127\.0\.0\.1:\d+$/)
        const redirect = connectedApp ? (await output.next()).value : undefined
        await use({ url, ca, redirect, async advance() {
          server.stdin.write('advance\n')
          expect((await output.next()).value).toBe('advanced')
        } })
      } finally {
        server.stdin.end()
        const timeout = setTimeout(() => server.kill(), 3000)
        await closed
        clearTimeout(timeout)
      }
    } finally {
      await rm(dir, { recursive: true, force: true })
    }
  }, { timeout: 120_000 }]
})

export async function signIn(page, name) {
  await page.getByRole('link', { name: 'Sign in with Google' }).click()
  await page.getByRole('link', { name }).click()
  await expect(page.locator('#records [data-row="1"]')).toBeVisible()
  await expect(page.locator('#identity')).toHaveText(name + '@example.test')
}
