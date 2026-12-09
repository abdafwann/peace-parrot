import { test } from 'node:test'
import { strict as assert } from 'node:assert'
import { spawn, spawnSync, execFile } from 'node:child_process'
import { promisify } from 'node:util'

const run = promisify(execFile)

test('session probe and password form work in a browser', { timeout: 60000 }, async (t) => {
  if (spawnSync('chromium', ['--version']).error) { t.skip('Chromium is not installed'); return }
  const server = spawn('node', ['node_modules/vite/bin/vite.js', '--host', '127.0.0.1', '--port', '5190', '--strictPort'], { stdio: 'ignore' })
  try {
    let ready = false
    for (let i = 0; i < 100; i++) {
      try { ready = (await fetch('http://127.0.0.1:5190/tests/wsSessionProbe.html')).ok; if (ready) break } catch {}
      await new Promise(resolve => setTimeout(resolve, 100))
    }
    assert.ok(ready, 'Vite test server did not start')
    for (const page of ['wsSessionProbe', 'changePassword']) {
      const { stdout } = await run('chromium', ['--headless', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage', '--virtual-time-budget=30000', '--dump-dom', `http://127.0.0.1:5190/tests/${page}.html`], { timeout: 40000, maxBuffer: 1024 * 1024 })
      const verdict = stdout.match(/<pre id="result">([^<]*)<\/pre>/)?.[1]
      assert.equal(verdict, 'PASS', `${page}: ${verdict}`)
    }
  } finally { server.kill() }
})
