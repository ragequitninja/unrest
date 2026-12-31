import type { App, Holder, RestoreSource, SettingsPart, Snapshot } from '@/api/types'
import { within } from '@/backups/job'

// Picked is one date of one source, at one place.
export interface Picked {
  source: RestoreSource
  holder: Holder
  snapshot: Snapshot
}

// Wanted is a date to start from, which a search found.
export interface Wanted {
  destination_id: string
  backup_id: string
  host: string
  snapshot: string
}

export const holderText = (h: Holder) =>
  `${h.backup_name}, ${h.this_server ? '' : `made by ${h.host}, `}on ${h.destination_name}${h.copied ? ' (a copy)' : ''}`

export const isOurs = (s: RestoreSource) => s.holders.some((h) => h.this_server)

export const parentOf = (path: string) => path.slice(0, path.lastIndexOf('/')) || '/'
export const nameOf = (path: string) => path.slice(path.lastIndexOf('/') + 1)

export interface Crumb {
  name: string
  path: string
}

// crumbs are the folders from the source's own down to at.
export function crumbs(root: string, at: string): Crumb[] {
  const out = [{ name: nameOf(root), path: root }]
  let path = root
  for (const name of at.slice(root.length).split('/').filter(Boolean)) {
    path += `/${name}`
    out.push({ name, path })
  }
  return out
}

// chosenPaths is what to ask for: the folder itself when all of it is ticked,
// which keeps the request short.
export const chosenPaths = (folder: string, entries: number, ticked: string[]) =>
  ticked.length > 1 && ticked.length === entries ? [folder] : ticked

type Part = SettingsPart['part']

export const partWords: Record<Part, string> = {
  shares: "Shares' settings",
  templates: 'Container templates',
  plugins: 'Plugins and their settings',
  users: 'Users and their passwords',
  network: 'Network settings',
  vpn: 'VPN tunnels',
  identity: 'Server name, Docker and VM settings',
  assignments: 'Disk assignments',
}

// partPaths: "config/passwd, shadow, smbpasswd".
export function partPaths(paths: string[]): string {
  let folder = ''
  return paths
    .map((p) => p.replace(/^\/boot\//, ''))
    .map((p) => {
      const same = parentOf(p) === folder
      folder = parentOf(p)
      return same ? nameOf(p) : p
    })
    .join(', ')
}

// settingsPaths are the files of the ticked parts, without those a folder among
// them brings already.
export function settingsPaths(parts: SettingsPart[], ticked: Part[]): string[] {
  const all = parts.filter((p) => ticked.includes(p.part)).flatMap((p) => p.paths)
  return all.filter((p) => !all.some((q) => q !== p && within(p, q)))
}

// usualFolder is where files go beside the share they came from, or nothing when
// this server doesn't have it: a new one could be open to the network.
export function usualFolder(from: string, shares: string[]): string {
  const share = shares.find((s) => within(from, s))
  return share ? `${share}/restored` : ''
}

// ownFolders are where an app keeps its data, which a restore sets aside.
export const ownFolders = (app?: App) =>
  app?.parts.filter((p) => (p.kind === 'folder' || p.kind === 'disk') && p.path).map((p) => p.path!) ?? []

// stackAside is how many folders a restore of a stack sets aside. What it has on
// the boot device is written over.
export const stackAside = (app?: App) =>
  app?.parts.filter(
    (p) => ['folder', 'volume'].includes(p.kind) || (p.kind === 'project' && !p.path?.startsWith('/boot/')),
  ).length ?? 0
