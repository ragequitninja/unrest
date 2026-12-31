import type { Destination, DestinationKind, HeldBackup, Place, S3Details } from '@/api/types'
import { cap, list, size } from '@/text/numbers'

export const kinds: Record<DestinationKind, string> = { disk: 'Disk or pool', s3: 'S3 storage', ssh: 'Server over SSH' }

export const kindIcons: Record<DestinationKind, string> = { disk: 'usb', s3: 'cloud', ssh: 'server' }

type Provider = S3Details['provider']

export const providers: Record<Provider, string> = {
  aws: 'Amazon S3',
  b2: 'Backblaze B2',
  wasabi: 'Wasabi',
  r2: 'Cloudflare R2',
  other: 'MinIO or another',
}

export const providerAddress: Record<Provider, string> = {
  aws: 's3.eu-west-2.amazonaws.com',
  b2: 's3.eu-central-003.backblazeb2.com',
  wasabi: 's3.eu-central-2.wasabisys.com',
  r2: '',
  other: '',
}

export const optionExample: Record<DestinationKind, string> = {
  disk: '-o local.connections=8',
  s3: '-o s3.connections=8',
  ssh: '-o sftp.connections=8',
}

// placeText: "Elements: WD Elements 14 TB, USB, 3.66 TB free". A pool or an
// array disk goes by its name alone.
export function placeText(p: Place, device: boolean): string {
  const what = device ? [p.label !== p.name && p.label, p.usb && 'USB'] : []
  const rest = [...what, p.free !== undefined && `${size(p.free)} free`].filter(Boolean).join(', ')
  return rest ? `${p.name}: ${rest}` : p.name
}

interface Tested {
  kind: DestinationKind
  disk: { place: string }
  s3: { address: string; bucket: string }
  ssh: { host: string; user: string }
}

// testLines are what a test shows as done, one for each of the daemon's four
// steps; a line the next step shares is left empty.
export function testLines(d: Tested): string[] {
  const looked = 'Looked for backups there'
  if (d.kind === 'disk') return [`${d.disk.place} is mounted`, '', 'The folder can be written to', looked]
  if (d.kind === 's3') {
    return [
      `Reached ${d.s3.address}`,
      'The key was accepted',
      `Wrote to ${d.s3.bucket}, read it back and removed it`,
      looked,
    ]
  }
  return [`Reached ${d.ssh.host}`, `Signed in as ${d.ssh.user}`, 'The folder can be written to', looked]
}

// heldHolds: "Server settings, media and photos".
export function heldHolds(h: HeldBackup): string {
  const settings = h.holds.some((x) => x.kind === 'settings')
  const system = h.holds.some((x) => x.kind === 'system')
  const apps = h.holds.filter((x) => x.kind === 'app' || x.kind === 'vm').map((x) => x.name.replace(/^container:/, ''))
  const folders = h.holds.filter((x) => x.kind === 'folder').map((x) => x.name.replace('/mnt/user/', ''))
  return cap(
    [settings && 'Server settings', system && "Another system's settings", list(apps), list(folders)]
      .filter(Boolean)
      .join(', '),
  )
}

// secretWhere says where the full secret key is, for the recovery sheet.
export function secretWhere(p: Provider): string {
  return p === 'other' ? 'The full key is where it was made.' : "The full key is in your provider's account."
}

export const freeText = (d: Destination) => (d.free === undefined ? '' : size(d.free))
