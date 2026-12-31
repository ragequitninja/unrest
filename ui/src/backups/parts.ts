import type { App, AppPart, BackupAppInput } from '@/api/types'

import { brings } from './job'

// Held is a part as one container has it.
export interface Held {
  part: AppPart
  kind: AppPart['kind']
  name: string
  // inside is where it is in the container.
  inside?: string
  // shared is whose it is, when it is backed up and counted there.
  shared?: string
}

export interface Box {
  name: string
  image?: string
  parts: Held[]
  // gone is one a stack no longer has, with a command still set for it.
  gone?: boolean
}

const nameOf = (p: AppPart) => (['folder', 'files', 'reads', 'disk'].includes(p.kind) ? (p.path ?? p.label) : p.label)
function whose(p: AppPart, name: string, path?: string): string | undefined {
  if (p.kind === 'project') return 'in the folder of its compose files'
  const owner = p.mounts![0]!.container
  if (!brings(p) || owner === name) return undefined
  return path ? `in ${owner}'s folder` : `shared with ${owner}`
}

function held(p: AppPart, name: string): Held[] {
  const all = p.mounts?.filter((m) => m.container === name) ?? []
  const whole = all.find((m) => !m.path)
  return (whole ? [whole] : all).map((m) => ({
    part: p,
    kind: p.kind === 'files' && m.read_only ? 'reads' : p.kind,
    name: m.path ?? nameOf(p),
    ...(brings(p) ? { inside: m.target } : {}),
    shared: whose(p, name, m.path),
  }))
}

// loose are an app's parts that aren't shown with one of its containers: all of
// them but for a stack.
export function loose(app?: App): Held[] {
  const all = app?.parts ?? []
  const some = app?.kind === 'stack' ? all.filter((p) => p.kind === 'project' || !p.mounts?.length) : all
  return some.map((part) => ({
    part,
    kind: part.kind,
    name: nameOf(part),
    ...(part.kind !== 'project' && brings(part) ? { inside: part.mounts?.[0]?.target } : {}),
  }))
}

// boxes are the containers of an app in the order they start, then those that
// only have a command.
export function boxes(app: App | undefined, a: BackupAppInput): Box[] {
  const here = app?.containers ?? (a.id.startsWith('container:') ? [a.id.slice(10)] : [])
  const more = Object.keys(a.commands ?? {}).filter((c) => !here.includes(c))
  return [
    ...here.map((name) => ({
      name,
      image: app?.images?.[name],
      parts: app?.kind === 'stack' ? app.parts.flatMap((p) => held(p, name)) : [],
    })),
    ...more.map((name) => ({ name, parts: [], gone: !!app && name !== '' })),
  ]
}

// aboutBox is what is said beside a container's name.
export function aboutBox(b: Box): string {
  if (b.gone) return "isn't in the stack any more"
  const nothing = b.image && b.parts.every((p) => p.kind === 'reads')
  return [b.image, nothing && 'keeps nothing of its own'].filter(Boolean).join(' · ')
}

export function commandNote(b: Box, a: BackupAppInput, stack: boolean): string {
  if (b.gone) return "Doesn't run, as the stack has no such container."
  const when = `just before ${stack ? 'the stack' : 'it'} is ${a.mode === 'stop' ? 'stopped' : 'read'}`
  return `Runs in ${b.name || 'the first container'} ${when}. Have it write to a folder above that is backed up.`
}

// withCommand is commands with one container's changed, in the daemon's order so
// that a form changed back is no longer changed.
export function withCommand(commands: BackupAppInput['commands'], name: string, text: string) {
  const all = Object.entries({ ...commands, [name]: text }).filter(([, c]) => c)
  return all.length ? Object.fromEntries(all.sort(([a], [b]) => (a < b ? -1 : 1))) : undefined
}
