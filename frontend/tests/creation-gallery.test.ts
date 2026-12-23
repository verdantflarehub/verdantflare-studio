import { strict as assert } from 'node:assert'
import test from 'node:test'
import { creationGallery } from '../src/platform/creation-gallery.ts'
import type { AppContext } from '../src/app-dashboard/types'

test('retry only posts the exact opt-in to its original account, organization and media type', async t => {
  const context = { appId:'video-mcp', userId:'a', organizationId:'team', stationId:'site', installationId:'video' } as AppContext
  const storage: Record<string,string> = {}
  Object.defineProperties(storage, {
    setItem: { value:(k:string,v:string) => { storage[k]=v } },
    getItem: { value:(k:string) => storage[k] },
    removeItem: { value:(k:string) => { delete storage[k] } }
  })
  Object.defineProperty(globalThis,'localStorage',{configurable:true,value:storage})
  t.after(() => { Reflect.deleteProperty(globalThis,'localStorage') })
  const calls: unknown[] = []
  t.mock.method(globalThis,'fetch',async (url:string, options: RequestInit) => {
    calls.push([url,options.method,JSON.parse(String(options.body))])
    return new Response(null,{status:calls.length===1?503:204})
  })
  const api=creationGallery(context)
  const entry={project:'personal',key:'original'}
  const signal=new AbortController().signal
  assert.equal(await api.register(entry,signal),false)
  for(const changed of [{organizationId:'other'},{userId:'other'},{appId:'image-mcp'}]){
    await creationGallery({...context,...changed}).retry(signal)
  }
  assert.equal(calls.length,1)
  await api.retry(signal)
  await api.retry(signal)
  assert.deepEqual(calls,Array(2).fill(['/studio/creation-gallery/video','POST',entry]))
})
