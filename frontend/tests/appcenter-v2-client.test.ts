import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import test from 'node:test'

import {
  createInMemoryIdempotencyKey,
  createV2Calibration,
  DESKTOP_FALLBACK_INTERVAL_MS,
  patchCardProgress,
  type CardV2,
  type ProgressEventV2,
  type ViewV2,
} from '../src/app-center/v2-client.ts'
import { createCommandStorage } from '../src/app-center/command-storage.ts'

test('v2 fixtures parse and patchCardProgress guards monotonicity and terminal cards', () => {
  const fixturePath = resolve(import.meta.dirname, 'fixtures/appcenter-v2/view.json')
  const view = JSON.parse(readFileSync(fixturePath, 'utf-8')) as ViewV2
  assert.equal(view.schemaVersion, 2)
  assert.equal(view.items.length, 6)

  const processingCard = view.items.find(c => c.state === 'processing')!
  assert.ok(processingCard && processingCard.progress)

  const validEvent: ProgressEventV2 = {
    schemaVersion: 2,
    type: 'progress',
    cardKey: processingCard.cardKey,
    appId: processingCard.appId,
    progress: {
      ...processingCard.progress,
      downloadedBytes: processingCard.progress.downloadedBytes + 1024,
    },
    emittedAt: '2026-12-08T06:01:00Z',
  }
  const patched = patchCardProgress(processingCard, validEvent)
  assert.equal(patched.progress?.downloadedBytes, processingCard.progress.downloadedBytes + 1024)

  // Regressive downloadedBytes must be ignored.
  const regressive = patchCardProgress(patched, {
    ...validEvent,
    progress: { ...validEvent.progress, downloadedBytes: processingCard.progress.downloadedBytes },
  })
  assert.equal(regressive.progress?.downloadedBytes, patched.progress?.downloadedBytes)

  // Mismatched operationId must be ignored.
  const wrongOp = patchCardProgress(patched, {
    ...validEvent,
    progress: { ...validEvent.progress, operationId: '01937a2b-0000-7000-8000-000000009999' },
  })
  assert.equal(wrongOp, patched)

  // Terminal card must never regress to processing via late progress event.
  const runningCard: CardV2 = view.items.find(c => c.state === 'running')!
  const unchanged = patchCardProgress(runningCard, {
    ...validEvent,
    cardKey: runningCard.cardKey,
    appId: runningCard.appId,
  })
  assert.equal(unchanged, runningCard)
  assert.equal(unchanged.state, 'running')
})

test('createV2Calibration pulls view on snapshot, patches locally on progress without view pull, and uses 90s desktop fallback', () => {
  assert.equal(DESKTOP_FALLBACK_INTERVAL_MS, 90_000)
  let reads = 0
  let progressCount = 0
  let capturedHandlers: { onSnapshot: (e: any) => void; onProgress: (e: any) => void } | undefined

  const cal = createV2Calibration(
    async () => { reads++ },
    handlers => {
      capturedHandlers = handlers
      return () => {}
    },
    () => { progressCount++ },
  )

  cal.activate('scope-1')
  assert.equal(reads, 1) // initial read

  capturedHandlers!.onProgress({ schemaVersion: 2, type: 'progress', cardKey: 'a', appId: 'a', progress: { operationId: '1' } })
  assert.equal(progressCount, 1)
  assert.equal(reads, 1) // progress NEVER triggers view read!

  capturedHandlers!.onSnapshot({ schemaVersion: 2, type: 'snapshot', revision: 'sha256:abc', cause: 'periodic', emittedAt: '2026-12-08T06:01:30Z' })
  assert.equal(reads, 2)
  cal.dispose()
})

test('createCommandStorage operates purely in memory without IndexedDB and idempotency keys are >= 16 chars', async () => {
  const key = createInMemoryIdempotencyKey()
  assert.match(key, /^[0-9a-f]{32}$/)
  const storage = createCommandStorage(undefined)
  const loaded = await storage.load('["u","o","s"]')
  assert.deepEqual(loaded.records, [])
  await storage.clear('["u","o","s"]')
  const afterClear = await storage.load('["u","o","s"]')
  assert.equal(afterClear.lease.epoch, 1)
})
