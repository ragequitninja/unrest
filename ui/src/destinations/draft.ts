import type { Destination, DestinationInput, DestinationKind, DiskDetails, S3Details, SSHDetails } from '@/api/types'

import { providerAddress, providers } from './words'

// What the owner types for one destination. Each kind keeps its own fields, so
// going back to another kind loses nothing.
export interface Draft {
  kind: DestinationKind
  name: string
  disk: Pick<DiskDetails, 'place' | 'folder'>
  s3: S3Details & { secret_access_key: string; region: string }
  ssh: SSHDetails
  signIn: 'key' | 'password'
  password: string
  pack_size: Destination['pack_size']
  compression: Destination['compression']
  extra_options: string
}

export function newDraft(kind: DestinationKind = 'disk'): Draft {
  return {
    kind,
    name: '',
    disk: { place: '', folder: '' },
    s3: {
      provider: 'b2',
      address: providerAddress.b2,
      bucket: '',
      folder: 'unraid',
      access_key_id: '',
      secret_access_key: '',
      region: '',
      connection: 'https',
    },
    ssh: { host: '', port: 22, user: 'backup', folder: '' },
    signIn: 'key',
    password: '',
    pack_size: 32,
    compression: 'auto',
    extra_options: '',
  }
}

// fromDestination is a saved destination to edit. Its secret stays with the
// daemon: left empty, it is kept.
export function fromDestination(d: Destination): Draft {
  const out = newDraft(d.kind)
  return {
    ...out,
    name: d.name,
    disk: d.disk ? { place: d.disk.place, folder: d.disk.folder } : out.disk,
    s3: d.s3 ? { ...d.s3, secret_access_key: '', region: d.s3.region ?? '' } : out.s3,
    ssh: d.ssh ? { ...d.ssh } : out.ssh,
    pack_size: d.pack_size,
    compression: d.compression,
    extra_options: d.extra_options,
  }
}

export const isDevice = (place: string) => place.startsWith('/mnt/disks/')

// usualFolder is suggested only on an Unassigned Devices disk: at the top of a
// pool or an array disk a new folder would become a share.
export const usualFolder = (place: string) => (isDevice(place) ? 'backups' : '')

// defaultName is the name a destination gets when the owner gives none.
export function defaultName(d: Draft, place?: { label: string; usb?: boolean }): string {
  if (d.kind === 's3') return d.s3.provider === 'other' ? 'S3 storage' : providers[d.s3.provider]
  if (d.kind === 'ssh') {
    const host = d.ssh.host.trim()
    if (!host) return 'Server'
    const first = /^[\d.:]+$/.test(host) ? host : host.split('.')[0]!
    return first.charAt(0).toUpperCase() + first.slice(1)
  }
  if (!place) return ''
  return place.usb ? 'USB disk' : place.label
}

export function filled(d: Draft, secretKept = false): boolean {
  if (d.kind === 'disk') return !!(d.disk.place && d.disk.folder.trim())
  if (d.kind === 's3') {
    const s = d.s3
    return !!(s.address.trim() && s.bucket.trim() && s.access_key_id.trim() && (secretKept || s.secret_access_key))
  }
  const h = d.ssh
  return !!(h.host.trim() && Number(h.port) && h.user.trim() && h.folder.trim() && (d.signIn === 'key' || d.password))
}

export function toInput(d: Draft, fallback = ''): DestinationInput {
  const out: DestinationInput = {
    name: d.name.trim() || fallback,
    kind: d.kind,
    pack_size: d.pack_size,
    compression: d.compression,
    extra_options: d.extra_options.trim(),
  }
  if (d.kind === 'disk') out.disk = { place: d.disk.place, folder: d.disk.folder.trim() }
  if (d.kind === 'ssh') {
    const { host, port, user, folder, fingerprint } = d.ssh
    out.ssh = {
      host: host.trim(),
      port: Number(port),
      user: user.trim(),
      folder: folder.trim(),
      ...(fingerprint ? { fingerprint } : {}),
    }
  }
  if (d.kind === 's3') {
    const s = d.s3
    const other = s.provider === 'other'
    const connection = other ? s.connection : 'https'
    out.s3 = {
      provider: s.provider,
      address: s.address.trim(),
      bucket: s.bucket.trim(),
      folder: s.folder.trim(),
      access_key_id: s.access_key_id.trim(),
      connection,
      ...(s.secret_access_key ? { secret_access_key: s.secret_access_key } : {}),
      ...(other && s.region.trim() ? { region: s.region.trim() } : {}),
      ...(connection === 'own_certificate' && s.fingerprint ? { fingerprint: s.fingerprint } : {}),
    }
  }
  return out
}

// details is what a test proves: everything but the name, and the fingerprint
// it is given on the way.
export const details = (d: Draft) =>
  JSON.stringify({ ...d, name: '' }, (key, v: unknown) => (key === 'fingerprint' ? undefined : v))

// needsTest is whether saving waits for a test: how it signs in, or what every
// restic command gets there, is no longer what worked.
export function needsTest(d: Draft, from: Draft): boolean {
  const login = (x: Draft) => JSON.stringify([x.s3, x.ssh, x.signIn, x.password, x.extra_options.trim()])
  return login(d) !== login(from)
}

export function trust(d: Draft, fingerprint?: string) {
  if (d.kind === 's3') d.s3.fingerprint = fingerprint
  else d.ssh.fingerprint = fingerprint
}
