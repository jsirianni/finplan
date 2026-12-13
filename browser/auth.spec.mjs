import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { test, expect } from '@playwright/test'

test('switching accounts clears other tabs and isolates plans and preferences', async ({ page, context }) => {
  test.setTimeout(120_000)
  const dir = await mkdtemp(join(tmpdir(), 'finplan-auth-'))
  const executable = join(dir, process.platform === 'win32' ? 'auth.exe' : 'auth')
  try {
    execFileSync('go', ['test', '-c', '-tags', 'browser', '-o', executable, './internal/web'],
      { cwd: join(import.meta.dirname, '..'), windowsHide: true, timeout: 90_000 })
    const server = spawn(executable, ['-test.run=^TestAuthBrowserServer$'],
      { stdio: ['pipe', 'pipe', 'inherit'], windowsHide: true })
    const closed = new Promise(resolve => server.once('close', resolve))
    try {
      const lines = createInterface({ input: server.stdout })
      const { value: url } = await lines[Symbol.asyncIterator]().next()
      expect(url).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/)
      const signIn = async name => {
        await page.getByRole('link', { name: 'Sign in with Google' }).click()
        await page.getByRole('link', { name }).click()
        await expect(page.locator('#records [data-row="1"]')).toBeVisible()
        await expect(page.locator('#identity')).toHaveText(name + '@example.test')
      }
      const signOut = async () => {
        await page.locator('#manage summary').click()
        await page.getByRole('button', { name: 'Sign out' }).click()
        await expect(page.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
        await expect(page.locator('#plans')).toHaveCount(0)
      }
      await page.goto(url)
      await signIn('alice')
      await page.locator('[data-action="new"]').click()
      await page.locator('#name').fill('Alice private')
      await page.locator('#submit').click()
      await expect(page.locator('#plans option:checked')).toHaveText('Alice private')
      await expect(page.locator('nav')).not.toHaveAttribute('inert')
      for (const selector of ['#theme', '[data-real="true"]']) {
        const saved = page.waitForResponse(r => r.url().endsWith('/preferences') && r.request().method() === 'PUT')
        await page.locator(selector).click()
        expect((await saved).ok()).toBeTruthy()
      }
      const other = await context.newPage()
      await other.goto(url)
      await expect(other.locator('#plans option:checked')).toHaveText('Alice private')
      await signOut()
      await expect(other.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
      await signIn('bob')
      await expect(page.locator('#plans option')).toHaveText(['Baseline'])
      await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
      await expect(page.locator('[data-real="true"]')).toHaveAttribute('aria-pressed', 'false')
      await signOut()
      await signIn('alice')
      await expect(page.locator('#plans option:checked')).toHaveText('Alice private')
      await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
      await expect(page.locator('[data-real="true"]')).toHaveAttribute('aria-pressed', 'true')
    } finally {
      server.stdin.end()
      const timeout = setTimeout(() => server.kill(), 3000)
      await closed
      clearTimeout(timeout)
    }
  } finally {
    await rm(dir, { recursive: true, force: true })
  }
})
