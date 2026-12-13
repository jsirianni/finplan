import { execFileSync, spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { test as base, expect } from '@playwright/test'

const test = base.extend({
  url: [async ({}, use) => {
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
        await use(url)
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

async function signIn(page, name) {
  await page.getByRole('link', { name: 'Sign in with Google' }).click()
  await page.getByRole('link', { name }).click()
  await expect(page.locator('#records [data-row="1"]')).toBeVisible()
  await expect(page.locator('#identity')).toHaveText(name + '@example.test')
}

test('switching accounts clears other tabs and isolates plans and preferences', async ({ page, context, url }) => {
  const signOut = async () => {
    await page.locator('#manage summary').click()
    await page.getByRole('button', { name: 'Sign out' }).click()
    await expect(page.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
    await expect(page.locator('#plans')).toHaveCount(0)
  }
  await page.goto(url)
  await signIn(page, 'alice')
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
  await signIn(page, 'bob')
  await expect(page.locator('#plans option')).toHaveText(['Baseline'])
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  await expect(page.locator('[data-real="true"]')).toHaveAttribute('aria-pressed', 'false')
  await signOut()
  await signIn(page, 'alice')
  await expect(page.locator('#plans option:checked')).toHaveText('Alice private')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await expect(page.locator('[data-real="true"]')).toHaveAttribute('aria-pressed', 'true')
})

// Revoke the session without broadcasting logout to the page.
async function revoke(page, url) {
  const info = await (await page.request.get(url + '/api/v1/session')).json()
  const logout = await page.request.post(url + '/api/v1/logout', {
    headers: { Origin: url, 'X-Finplan-View': info.View }
  })
  expect(logout.status()).toBe(204)
}

for (const offset of [-120_000, 120_000]) {
  test('one-minute expiry with browser offset ' + offset + 'ms', async ({ page, url }) => {
    await page.clock.install({ time: new Date(Date.now() + offset) })
    await page.goto(url)
    await signIn(page, 'alice')
    await revoke(page, url)
    await page.clock.fastForward(30_000)
    await expect(page.locator('#records [data-row="1"]')).toBeVisible()
    await page.clock.fastForward(31_000)
    await expect(page.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
    await expect(page.locator('#plans')).toHaveCount(0)
  })
}

test('a resumed tab rechecks the session before showing its plan', async ({ page, url }) => {
  await page.goto(url)
  await signIn(page, 'alice')
  const resume = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  const checked = page.waitForResponse(r => r.url().endsWith('/api/v1/session'))
  await resume()
  expect((await checked).status()).toBe(200)
  await expect(page.locator('#records [data-row="1"]')).toBeVisible()
  await revoke(page, url)
  await resume()
  await expect(page.getByRole('link', { name: 'Sign in with Google' })).toBeVisible()
  await expect(page.locator('#plans')).toHaveCount(0)
})
