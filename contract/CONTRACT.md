# The repository format

What a destination holds, and the rules a program follows to read it or write beside others in it. The format is a plain [restic](https://restic.net) repository with agreed tags, paths and times. restic alone can open, list, restore and check it.

Version 1. A change that an existing reader would get wrong raises the number here and in `app.json`.

"Must" is a rule. Anything else is how this plugin does it.

## The repository

- One destination is one restic repository of version 2, made by `restic init`. restic 0.14 or later reads it. This plugin runs 0.20.0.
- Several servers and several programs may use one repository at once. Each file is stored once between them.
- A second destination that receives copies is made with `restic init --from-repo <first> --copy-chunker-params`. Without that the copies are still right, but a file that both destinations back up is stored twice in the one that gets copies.
- Pack size and compression are each writer's own choice.

### The recovery key

The repository has one password, called the recovery key. It is one of:

- 32 symbols of `23456789ABCDEFGHJKLMNPQRSTUVWXYZ` in groups of four with a space between: `2345 6789 ABCD EFGH JKLM NPQR STUV WXYZ`. The spaces are part of the password. A program that asks for a key should take these symbols in any case and spacing, and put them in this form.
- The owner's own passphrase of 20 characters or more, taken exactly as typed.

restic drops white space around the password in a file, so a key kept in one may end with a line end.

## Snapshots

A backup is a named set of sources: folders, apps, virtual machines, the server's settings. A run of it makes one snapshot for each source.

| | Rule |
|---|---|
| Host | `--host` is the server's id, and must be different on every server. Here it is the server's name in lower case as it was at setup, a dash and four random characters: `tower-m3xe`. It stays when the server is renamed |
| Time | `--time` must be the start of the run to the second, the same for each of its snapshots. One run is one backup id and one time |
| Tags | Must have one `backup:<id>` and one source tag. No tag has a comma |
| Paths | Must be the absolute paths the files have on the server. Nothing is read in one place and stored as another |

restic keeps a snapshot's paths in the order they were given, and `restic snapshots` prints them sorted. A reader must not rely on the order.

### Backup ids

An id is made once, kept when the backup is renamed, and must never be used again for another. Here it is the name in `a-z`, `0-9` and `-`, a dash, and four random characters of `a-z` and `2-7`: `nightly-k7qd`.

The random part matters. If two servers used the same id, a keep rule that goes by the id alone would thin the other's snapshots of every source under it, whatever the folders. A program that makes ids must also avoid every id it finds in the repository.

A reader must take any id without a comma, as other writers may make them differently.

### Source tags

| Tag | Source | Paths |
|---|---|---|
| `folder:<key>` | One folder | The folder |
| `app:container:<name>` | A Docker container | See [Apps](#apps) |
| `app:<name>` | A compose stack | The same |
| `folder:<key of /var/lib/unrest/vms/<name>>` and `vm:<name>` | A libvirt virtual machine | See [Virtual machines](#virtual-machines) |
| `folder:<key of /boot>` and `unraid:settings` | An Unraid server's settings | See [Settings](#settings) |
| `system` | Another system's settings | Whatever that system keeps |

A folder's key is the first 16 hexadecimal digits of the SHA-256 of its path, with no slash at the end. `/mnt/user/Documents` is `cc26e6c4c085f0cb`:

```sh
printf %s /mnt/user/Documents | sha256sum | cut -c1-16
```

The same path gives the same key on every server, so a folder that two servers back up is recognisably one source with two hosts.

The settings and a virtual machine have a folder's tag as well, so that a program which knows neither of theirs can still offer them as folders, to restore into another one.

`system` belongs to other programs. An Unraid server's settings must not have it. A reader that isn't the program that wrote such a snapshot may offer it for restoring into a folder, and must not put it back in place.

A snapshot with a `backup:` tag and no source tag known here should be listed by its paths.

## Apps

An app's snapshot has these paths, as far as the app has them:

1. The folders it keeps its state in. A shared folder it only uses, such as a film library, is not in the snapshot and is listed in `app.json`.
2. Its named volumes, at `/var/lib/docker/volumes/<volume>/_data`.
3. Its template, `/boot/config/plugins/dockerMan/templates-user/my-<Name>.xml`, or a stack's project folder.
4. `/var/lib/unrest/apps/<name>`, a folder with `app.json` and `inspect.json`, both written just before the run. This path is part of the format and the same on every server, whatever the program is called.

`inspect.json` is the output of `docker inspect` for the app's containers: a list with one entry for each.

`app.json`:

| Field | |
|---|---|
| `version` | 1 |
| `os`, `os_version` | `unraid` and its version, `7.4.1` |
| `kind` | `dockerman`: made from a template. `compose`: a stack. `container`: made by hand, with no template |
| `name` | The container's or the stack's name, as in the tag |
| `image` | The image it ran |
| `icon`, `webui` | Addresses, as in the template. Left out when it has none |
| `autostart`, `autostart_wait` | Whether Unraid starts it with Docker, and the seconds it waits after |
| `running` | Whether it ran when the backup began |
| `template` | Where its template is. Only for `dockerman` |
| `project_dir` | Where its project is. Only for `compose` |
| `parts` | Each folder it mounts: `kind` (`folder` for its own, `files` for shared ones, `volume`), `path` on the server, `target` in the container, `included` when it is in the snapshot |

```json
{
  "version": 1,
  "os": "unraid",
  "os_version": "7.4.1",
  "kind": "dockerman",
  "name": "plex",
  "image": "lscr.io/linuxserver/plex:latest",
  "webui": "http://[IP]:[PORT:32400]/web",
  "autostart": true,
  "autostart_wait": 0,
  "running": true,
  "template": "/boot/config/plugins/dockerMan/templates-user/my-plex.xml",
  "parts": [
    {"kind": "folder", "path": "/mnt/user/appdata/plex", "target": "/config", "included": true},
    {"kind": "files", "path": "/mnt/user/Media", "target": "/media", "included": false}
  ]
}
```

A reader must ignore fields it doesn't know. The files were read with the app stopped unless the owner chose to keep it running, and nothing in the snapshot says which.

## Virtual machines

A machine's snapshot has these paths, as far as the machine has them:

1. `/var/lib/unrest/vms/<name>`, a folder with `vm.json` and `domain.xml`, both written just before the run.
2. Its disks that are files, each with the files below it when snapshots are kept of it. A disk is stored as it is on the server, raw or qcow2.
3. Its UEFI variables, `/etc/libvirt/qemu/nvram/<uuid>_VARS-….fd`.
4. Its TPM's state, `/etc/libvirt/qemu/swtpm/tpm-states/<uuid>`.

`domain.xml` is libvirt's definition of it, as `virsh dumpxml --inactive --security-info` gives it. It can hold a VNC password.

`vm.json` has `version` (1), `os` and `os_version`, `kind` (`vm`), `name` as in the tag, `uuid`, `autostart`, `running` (whether it ran when the backup began), and `parts`: `kind` (`disk`, `nvram` or `tpm`), `path`, and `included` when it is in the snapshot.

A name with a comma can't be in a tag, so such a machine can't be backed up. The disks were read with the machine off, paused, or running on a snapshot. Nothing says which, so a reader should treat them as after a power cut.

A definition can have a program run as root and give the machine any file or device of the server. A program must not define a machine from a backup without showing its owner what that asks for.

## Settings

An Unraid server's settings snapshot has these paths:

| Path | What |
|---|---|
| `/boot` | The boot device, with the system's own files, so a new one can be made from it. Without `previous`, `prev`, `logs`, `System Volume Information` and the plugin's downloaded packages |
| `/etc/libvirt/qemu` | The virtual machines' definitions, NVRAM and TPM state. Only when the VM manager runs |
| `/var/lib/docker/unraid-autostart` | The order the apps start in. Only when Docker runs |

It holds passwords and private keys, among them this plugin's recovery keys. The key of a disk encrypted by Unraid is not on the boot device and not in it.

`restic dump --archive zip <snapshot>:/boot /` makes a zip with the boot device's files at its root.

Putting `/boot/config/super.dat` back can start the array with old disk assignments, so a program should leave it out unless asked.

## Sharing a repository

- **Forget** must be `restic forget --tag backup:<own id> --host <own server id> --group-by=tags` with keep options. Never without the tag, never by host alone, never with another program's id.
- A backup nobody owns any more stays until someone deletes it on purpose. Deleting everything in a repository deletes every server's backups, and a program must say so first.
- **Prune and check** may be run by any of them. They work on the whole repository, and a prune removes only what no snapshot uses.
- **Repair** changes every server's backups. `restic repair index` comes first, always: a lost index file looks like lost data, and `restic repair snapshots --forget` would then remove backups whose data is all there.
- **Locks.** Prune, check and forget shut every other writer out while they run, and readers that don't pass `--no-lock`. So every command that writes should pass `--retry-lock`. `restic unlock` may be run after a command has reported the repository locked, which removes only stale locks: those not refreshed for 30 minutes, and those of a process that is gone from the same machine. `--remove-all` must not be used.
- **Reading** needs no lock: `--no-lock` lists and restores while another server writes. Only a prune at the same moment can get in its way.
- Each server has its own cache.

## The sample

`sample.sh` makes a repository in this format with restic and nothing else. `sample.tar` is what it made, for tests that can't run it. Its key is the one above.

| Host | Backup | Sources | Runs, in UTC |
|---|---|---|---|
| `tower-m3xe` | `nightly-k7qd` | The settings, the container `plex`, `/mnt/user/Documents` | 10 and 11 January 2026, 03:00:00 |
| `tower-m3xe` | `projects-x2fm` | `/mnt/cache/projects` | The same days, 05:30:00 |
| `attic-p5rn` | `nightly-b6wz` | The stack `paperless`, `/mnt/user/Documents` | The same days, 04:00:00 |
| `cellar` | `home` | `/srv/system`, tagged `system`, and `/srv/photos`, from a program that makes ids without a random part | The same days, 02:00:00 |

It has no virtual machine. That is 16 snapshots. Between tower's runs `notes.txt` changes, `letters/landlord.txt` is new and `old.txt` is gone.

The script writes to `/mnt` and `/boot`, so it wants an empty container and refuses to run where those hold a server:

```sh
docker run --rm -v "$PWD:/work" -e RESTIC_BIN=/work/restic debian:13 /work/sample.sh /work/repository
```

Snapshot ids and pack names differ on every run, as restic encrypts with random numbers. Times, tags, paths and contents don't.
