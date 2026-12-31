import { api, must } from '@/api/client'
import { load } from '@/store'

export async function saveDataFolder(path: string) {
  must(await api.PUT('/v1/settings/data-folder', { body: { path: path.replace(/\/+$/, '') } }))
  await load('status')
}
