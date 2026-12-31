# The first backup

Open **Unrest**. A new install shows the steps on **Overview**.

The plugin keeps its history in a folder on a pool: `system/unrest`, on the pool that has the `system` share. A server without that share has to choose one first, under **Settings**, **Data folder**. Nothing runs until it has.

## 1. Where backups go

Choose **Add Destination**.

- **Disk or pool.** A USB disk mounted by the Unassigned Devices plugin, a pool, or an array disk. Quick, but it burns down with the house.
- **S3 storage.** Backblaze B2, Wasabi, AWS, a MinIO server and others. You need the bucket, the endpoint and a key pair.
- **A server over SSH.** Any computer that accepts SFTP. The plugin shows its own public key for you to add there, and asks you to confirm the server's fingerprint.

**Test** checks that the plugin can write there. Then you get the recovery key. Save it somewhere other than this server, in a password manager or on paper. Nothing is backed up there until you say you have: see [The recovery key](recovery-key.md).

A disk in the server and a second place elsewhere cover most things that go wrong. Start with one and add the other as a copy.

## 2. What to back up, and when

Choose **Add Backup Job**. It starts with nothing in it, each night at 03:00. Add what you want backed up.

- **This server's settings** are the boot device, the VMs' definitions and the containers' start order.
- **Docker containers** bring their appdata and their template. A container is stopped while its files are read, and started again after. Choose **keep running** for one that mustn't stop, and give a database a command to run first, such as a dump: open the container on the job's page and fill in **Run in it first**. Folders a container only uses, like a film library, don't come with it: add them as shares.
- **Compose stacks** are listed among the containers and added as a whole. They bring their compose files and what each of their containers keeps, and are stopped and started together. Open one to see its containers. Each can have a command of its own. They run one after the other, in the order the containers start, before the stack is stopped. When one fails the others still run and the stack is backed up all the same, with a warning.
- **Virtual machines** bring their disks, their UEFI and TPM state and their definition. Choose for each what happens while its disks are read: see [Virtual machines](virtual-machines.md).
- **Shares and folders** are any share, or a folder on a pool or disk. **Exclusions** leave things out.

**Advanced** takes [extra options for restic](extra-options.md). Most jobs need none.

**Retention Policy** says how many backups are kept. **Recommended** keeps every backup for 7 days, one a week for 4 weeks and one a month for a year. Only what changed takes up room.

Several jobs can go to one destination: documents every hour, say, and films once a week.

## 3. A second place

**Add Copy Job** copies backups from one destination to another after they are made, or on a schedule of its own. The containers aren't stopped again for it.

## Check that it works

Choose **Back Up Now** and wait for it to finish. The first one takes long, as everything is new. Then [get a file back](restoring.md#files-and-folders) into another folder. A backup you have never restored from is a guess.

The plugin uses Unraid's notifications when a backup fails or hasn't run for some days. Make sure those reach you, in **Settings**, **Notification Settings**.

## When the array is stopped

Nothing runs while the array is stopped. A backup that was running stops with the array and runs again after it starts.
