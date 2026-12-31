[![Check](https://github.com/ragequitninja/unrest/actions/workflows/check.yml/badge.svg)](https://github.com/ragequitninja/unrest/actions/workflows/check.yml)

# Unrest

Unrest is a backup plugin for [Unraid](https://unraid.net) 7.2 and later. It backs up the server's settings, Docker containers, virtual machines and shares with [restic](https://restic.net) to a disk, S3 storage or an SSH server, and restores them from the webGui.

For installation and usage, see the [documentation](docs/README.md). Questions and bug reports go to the [issue tracker](https://github.com/ragequitninja/unrest/issues).

## Features

- **The whole server**: the boot device, Docker containers and compose stacks with their appdata, virtual machines with their disks, and any share or folder.
- **Three kinds of destination**: a disk or pool, S3-compatible storage such as Backblaze B2, or any server that accepts SFTP. A copy job keeps a second destination in step with the first.
- **Encrypted and incremental**: restic encrypts everything before it leaves the server and sends only what changed.
- **Consistent**: a container is stopped while its appdata is read, or runs a dump command first. A VM is shut down, paused or read from a snapshot.
- **Restores from the webGui**: a file, a container, a VM, the settings or a dead boot device.
- **No lock-in**: a destination is a plain restic repository with a [documented layout](contract/CONTRACT.md), so [restic alone can open it](docs/plain-restic.md).

## Quick start

In the webGui, open **Plugins**, then **Install Plugin**, and paste:

```
https://github.com/ragequitninja/unrest/releases/latest/download/unrest.plg
```

Then open the **Unrest** tab:

1. Add a destination and save its recovery key somewhere other than the server.
2. Add a backup job and choose what goes in it.
3. Choose **Back Up Now**, then restore a file to check that it works.

[The first backup](docs/first-backup.md) covers each step, and [What isn't covered](docs/not-covered.md) lists the limits.

The plugin also has console commands. `unrest --help` lists them:

```sh
unrest status
unrest run BACKUP
```

## Building

Go, Node, golangci-lint, xz and GNU tar (`brew install gnu-tar` on a Mac).

```sh
npm --prefix ui ci
make check
make build VERSION=2026.12.30
packaging/build.sh 2026.12.30
```

`packaging/build.sh` leaves the package and the `.plg` in `dist/`. Builds are reproducible: the same source and tools give the same bytes.

`make run` serves the built page on a made-up server at http://127.0.0.1:8090, with no Unraid needed.

To try a build on a server, copy the package and the `.plg` to `/root` there. If the server has no internet, add restic's file, which `packaging/product.env` names with its hash:

```sh
mkdir -p /boot/config/plugins/unrest
cp /root/unrest-*.txz /root/restic_*_linux_amd64.bz2 /boot/config/plugins/unrest/
plugin install /root/unrest.plg
```

A file that is there with the right hash isn't downloaded. Leave restic's out of the `cp` to have it fetched from its release page. Use a new version for each build: the browser keeps the page's files until the version changes.

## Testing

`make check` runs the linters and the unit tests, and the tests against real restic when `RESTIC_BIN` names one.

`packaging/test/run.sh` runs the built package against the webGui's own code, in a container with its PHP, its nginx locations, its plugin manager and Slackware's package tools:

```sh
git clone --depth 1 --branch 7.4.1 https://github.com/unraid/webgui /tmp/webgui
packaging/test/run.sh /tmp/webgui 7.4.1 8.4
```

7.2.0 goes with PHP 8.3. It covers install, update, a damaged update, a boot without a network, removal, the array's events, the shim and the page. It can't cover a real array, Docker, a boot device or Unraid's own nginx.conf.

## Releasing

1. Fill in `packaging/product.env`, `ca_profile.xml` and `plugins/`. A release refuses to build with the placeholders.
2. Add the version to the top of `packaging/CHANGES.md`.
3. Push a tag that is the date, `2026.12.30`, with a letter for a second one that day, `2026.12.30a`.

For a new restic, change `RESTIC_VERSION` and `RESTIC_SHA256` in `packaging/product.env` and run `packaging/check-restic.sh`, which checks them against restic's signature.

## License

Copyright (C) 2026 RageQuitNinja.

Unrest is licensed under the GNU General Public License, version 2 or any later version ([LICENSE](LICENSE)).
