### 2026.12.31

- First published release.

### 2026.12.30a

- A backup job and a copy job can have extra options for restic of their own, under Advanced. A backup job's can be some of restic's backup options too, such as `--read-concurrency`.

### 2026.12.30

- The upload speed limit no longer slows backups to a disk of this server. Only S3 and SSH are held to it, as the settings say.
- A run on a schedule can wait for the mover for as long as it takes, for a number of hours, or not at all.
- Tidying up is called pruning. It is daily or weekly, on the day and at the time you choose, or disabled. A server that did it once a month now does it every week.
- Backups run at low, normal or high process priority, normal on a new install.
- The plugin has a licence, GPL-2.0-or-later.
- restic's logo is beside its name on the overview.
- The page explains less. What a setting does is in its help.

### 2026.12.29c

- Virtual machines can be backed up and restored. Each is shut down, paused or read from a snapshot while it is backed up.
- A new backup job starts with nothing in it.
- The menu says Unrest.
- A compose stack is shown container by container: what each keeps, and where that is inside it.
- Each container of a stack can have a command of its own to run before the backup. One set before still runs where it did.
- Restoring a stack says what is done with a stack. It described a container.
- A container that maps a single file of a share, rather than its folder, is backed up. It was left out before.
- A copy job whose last copy failed says so when no backups are waiting, in place of "0 backups waiting".

### 2026.12.29b

- The Plugins page calls it Unrest.
- The icon is the clock alone.

### 2026.12.29a

- A share that lost most of its files is noticed at a destination that was away when the server started too, and its last whole backup stays.
- A list of backups that can't be read is an error, not an empty list.

### 2026.12.29

- First version.
