# Extra options for restic

The plugin runs restic with options that suit most servers. **Extra options for restic**, under **Advanced**, adds your own. Leave it empty unless there is something you want to change.

| Set on | Added to |
|---|---|
| A destination, in **Advanced View** | Everything restic does there: backups, copies, checks, pruning and restores |
| A backup job | Each backup the job makes |
| A copy job | Each copy the job makes |

Type them as you would in a terminal, with quotes around anything that has a space or a `*` in it:

```
--read-concurrency=4 --iexclude='*.iso'
```

## Options for all three

| Option | What it does |
|---|---|
| `-o local.connections=8` | How many files restic reads or writes at once on a disk. It is 2 without this |
| `-o s3.connections=8` | The same for S3 storage. It is 5 without this |
| `-o sftp.connections=8` | The same for a server over SSH. It is 5 without this |
| `-o s3.storage-class=STANDARD_IA` | The storage class of new files, on AWS |
| `--limit-download=5000` | Reads from a destination no faster than this, in KiB a second. It slows restores too when set on the destination |

restic's other `-o` options work as well, apart from the few the plugin sets itself. So do `--stuck-request-timeout`, `--http-user-agent`, `--tls-client-cert`, `--no-extra-verify` and `--verbose`.

## Options for a backup job only

| Option | What it does |
|---|---|
| `--read-concurrency=4` | How many files are read at once. It is 2 without this. More helps on an SSD and can slow a hard disk down |
| `--iexclude='*.iso'` | Leaves files out by name, in capitals or not |
| `--exclude-larger-than=4G` | Leaves out files larger than this |
| `--exclude-if-present=.nobackup` | Leaves out what is in any folder that has a file with this name |
| `--exclude-caches` | Leaves out folders that programs have marked as a cache |
| `--one-file-system` | Leaves out other file systems inside a folder, such as a ZFS dataset or a Btrfs subvolume |
| `--no-scan` | Doesn't count the files first, so the run can't say how far it is |
| `--with-atime` | Keeps when each file was last opened |
| `--ignore-ctime`, `--ignore-inode` | Look at less when deciding whether a file has changed |

**These apply to everything in the job**: its shares, its containers and VMs, and the server's settings. What an option leaves out isn't in the backup and can't be restored, and the run doesn't list it. `--exclude-larger-than=4G`, for example, also leaves out a container's database once its file grows past 4 GB. To leave something out of the shares alone, give them a job of their own.

## What is refused

The page refuses options the plugin sets itself, and any it doesn't know. Most have a place of their own:

| Instead of | Use |
|---|---|
| `--exclude` | **Exclusions** on the backup job |
| `--limit-upload` | **Upload speed limit** in **Settings** |
| `--pack-size`, `--compression` | **Pack size** and **Compression** on the destination |

The repository, its key, the server's name, the tags and the time of a backup can't be changed.

## When an option is wrong

- **On a destination**, **Test** runs with the options, so a mistake shows there.
- **On a job**, a wrong value shows when the job next runs. The run fails, and its log under **Activity** says why. Choose **Back Up Now** after a change to find out at once.
- **The same `-o` option can't have two values in one run.** `-o s3.connections=4` on the destination and `-o s3.connections=8` on the job make the run fail. So do different values on the two destinations of a copy job. Set it in one place, or to the same value.
