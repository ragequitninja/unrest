import { api, must } from '@/api/client'
import { toOverview } from '@/dialogs/go'
import { load } from '@/store'

export async function runBackup(id: string) {
  must(await api.POST('/v1/backups/run', { body: { backup_ids: [id], copies: true } }))
  await load('runs')
  toOverview()
}

export async function runCopy(id: string) {
  must(await api.POST('/v1/copies/{id}/run', { params: { path: { id } } }))
  await load('runs')
  toOverview()
}
