# Opening a backup without this plugin

Backups are ordinary [restic](https://restic.net) repositories. Any computer with restic 0.14 or later can open them, with the recovery key and nothing else.

A USB disk from the server is usually formatted XFS, Btrfs or ZFS, which needs a Linux computer.

The commands below use a disk. The recovery sheet has what to type after `-r` for your destination. For S3, set the two keys first:

```sh
export AWS_ACCESS_KEY_ID=...
export AWS_SECRET_ACCESS_KEY=...
```

restic asks for a password: that is the recovery key, with its capitals and spaces.

## See what is there

```sh
restic -r /mnt/disk/backups snapshots
```

Each share, container and copy of the settings is a snapshot of its own. The tags say what it is:

| Tag | |
|---|---|
| `backup:nightly-k7qd` | The backup job it belongs to |
| `folder:...` | A share or folder. The paths column says which |
| `app:container:plex` | A container, with its appdata and template |
| `unraid:settings` | The boot device |

## Get things back

The newest copy of a share, into a folder called `restored`:

```sh
restic -r /mnt/disk/backups restore latest --path /mnt/user/Documents --target restored
```

A container:

```sh
restic -r /mnt/disk/backups restore latest --tag app:container:plex --target restored
```

One from an earlier date: put its ID, the first column of `snapshots`, in place of `latest`.

Look for a file in every backup:

```sh
restic -r /mnt/disk/backups find 'landlord*'
```

Look around as if it were a folder, on Linux or a Mac with FUSE:

```sh
restic -r /mnt/disk/backups mount /mnt/look
```

## On the server

`restic` works in Unraid's Terminal as well. Reading is always safe. Don't run `forget`, `prune` or `unlock --remove-all` by hand while a backup runs.

The full format is in [CONTRACT.md](../contract/CONTRACT.md).
