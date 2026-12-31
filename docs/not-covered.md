# What isn't covered

- **Virtual machines' disks, unless you add the VM to a job.** This server's settings only bring their definitions. The `domains` share added as a folder is copied while the disks of running VMs change, and may not start when you put it back.
- **Whole disks passed through to a VM.** Only disks that are files on this server are backed up. The job's page lists the others.
- **A VM's memory.** One that is paused or read from a snapshot comes back as after a power cut.
- **Folders a container only uses**, such as media. The job's page lists them. Add them as shares.
- **A container kept running** is read while it writes. A database can come back damaged unless you give it a command that makes a dump first.
- **Docker's image and libvirt's image** are never read. Images are downloaded again when a container is restored.
- **Folders from other computers**, under `/mnt/remotes`, unless you choose one.
- **The key of an encrypted array.** If your disks are encrypted, the passphrase or key file isn't on the boot device and isn't in any backup. Keep it with the recovery key.
- **Deleted on purpose.** The server can delete its own backups, so someone who takes over the server can too. A second destination on a server with snapshots of its own, or a bucket with object lock, helps.
- **Files that changed without looking changed.** Shares are compared by size and date. A program that changes a file and puts its date back, as VeraCrypt does by default, isn't noticed until the share is next read in full, once a month unless you change that in **Settings**.
- **Parity isn't a backup**, and neither is this without a copy outside the house.
