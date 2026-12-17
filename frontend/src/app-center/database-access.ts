export interface DatabaseAccess {
  appId: string
  version: string
  installed: boolean
  granted: boolean
  requested: boolean
  purpose: string
}

export async function readAccess(): Promise<DatabaseAccess[]> {
  const response = await fetch('/studio/appcenter/v2/database-access', { cache: 'no-store', credentials: 'same-origin' })
  if (!response.ok) throw new Error('无法读取应用权限，请稍后重试')
  return response.json()
}

export async function repairAccess(appId: string) {
  const response = await fetch('/studio/appcenter/v2/database-repair', {
    method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ appId }),
  })
  const result = await response.json()
  if (!response.ok || result.status !== 'verified' || result.appId !== appId)
    throw new Error(result.message || '读写验证未通过，请重试')
}
