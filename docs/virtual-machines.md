# Virtual machines

Add a VM to a backup job under **Virtual Machines**, with **Add VM**. Its backup has its disks that are files on this server, its UEFI settings, its TPM state and its definition.

## While its disks are read

A disk copied while the VM writes to it may not start again, so each VM has one of these:

| | The VM | Its disks in the backup |
|---|---|---|
| **Shut down** | Is off until its disks are read, then starts again | Whole |
| **Pause** | Stands still until its disks are read. Its clock is behind afterwards until it is set again, and connections to it may break | As after a power cut |
| **Snapshot, keep running** | Runs on, writing to a file beside each disk. That is merged into the disk afterwards | As after a power cut. With the QEMU guest agent in the VM, its files are whole |

Current versions of Windows, Linux and most databases recover from a power cut by themselves. **Shut down** is the one that doesn't rely on it.

The first backup reads all of a disk and can take hours for a large one. Later ones read a disk that changed in full again, but send only what is new.

A VM that is off, or that you paused yourself, is read as it is and left so.

## If something goes wrong

- **It doesn't shut down.** It has 10 minutes and is never forced. Then it isn't backed up, and the run says so. Its older backups are kept. Windows with someone logged in, and VMs without ACPI, are the usual ones: install the guest agent, or choose another way.
- **There isn't enough room for a snapshot.** It needs 8 GB free where the disk is, for what the VM writes meanwhile.
- **The server or the plugin stops halfway.** A VM that was shut down or paused goes on once the plugin runs again. A snapshot that was left is merged then too. Until that is done, the VM runs from both files: don't delete one whose name ends in `.unrest-snapshot`.
- **A snapshot can't be merged.** **Overview** says so, and it is tried again every 10 minutes. The VM runs on.

Snapshots you made on the VMs page are backed up with the disk they are of. The list of them on that page is not.

## Getting one back

See [Restoring](restoring.md#a-virtual-machine).
