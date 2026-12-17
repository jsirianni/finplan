import { spawn } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test as base, expect } from '@playwright/test'

export { expect }

export function serverEnv(env) {
  return Object.fromEntries(Object.entries(env).filter(([name]) => !/^FINPLAN_/i.test(name)))
}

function readyURL(server) {
  return new Promise((resolve, reject) => {
    let output = ''
    server.once('error', reject)
    server.once('close', code => reject(new Error('Finplan stopped before startup, exit ' + code)))
    server.stdout.setEncoding('utf8').on('data', function read(chunk) {
      output += chunk
      const url = output.match(/http:\/\/127\.0\.0\.1:\d+\//)
      if (url) {
        server.stdout.off('data', read)
        resolve(url[0])
      }
    })
  })
}

export const test = base.extend({
  startServer: async ({}, use) => {
    const dir = await mkdtemp(join(tmpdir(), 'finplan-browser-'))
    const binary = process.platform === 'win32' ? 'finplan.exe' : 'finplan'
    let stop
    const start = async () => {
      await stop?.()
      const server = spawn(join(import.meta.dirname, '..', 'dist', binary),
        ['--server-port', '0', '--database-path', join(dir, 'test.db')],
        { env: serverEnv(process.env), stdio: ['ignore', 'pipe', 'inherit'], windowsHide: true })
      const closed = new Promise(resolve => server.once('close', resolve))
      stop = async () => {
        server.kill()
        await closed
      }
      const timeout = setTimeout(() => server.kill(), 10_000)
      try {
        return await readyURL(server)
      } finally {
        clearTimeout(timeout)
      }
    }
    try {
      await use(start)
    } finally {
      await stop?.()
      await rm(dir, { recursive: true, force: true })
    }
  },
  page: async ({ page, startServer }, use) => {
    await page.goto(await startServer())
    await expect(page.locator('#records [data-row="1"]')).toBeVisible()
    await use(page)
  },
})
