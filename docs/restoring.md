# Getting things back

Everything is on the **Restore** tab. Choose what to get back, which backup job kept it, and the date.

## Files and folders

1. Set **What to get back** to **Files and folders** and choose the share.
2. Under **As on**, choose a date from before the file was lost or changed.
3. Browse to it, or type part of its name under **Find a file**.
4. Tick what you want, and choose:
   - **Restore To Where It Was**. When a file is there already, you choose whether to keep both, replace it or skip it.
   - **Restore To Another Folder**, to compare first.
   - **Download**, to your computer. Several items come as a zip.

## A container

1. Set **What to get back** to **A Docker container** and choose it.
2. Choose the date, then **Restore**.

The container is stopped and its appdata folder is renamed to end in `.before-restore`. Its data and template are put back, the container is made again from the template, and started if it was running when it was backed up.

Check that it works, then delete the `.before-restore` folder.

If the container can't be made again, its files are back all the same, and the page says so. On the **Docker** tab choose **Add Container** and pick its template from the list.

## A compose stack

A stack is in the same list, and comes back as a whole.

Its containers are stopped and its folders are renamed to end in `.before-restore`. Its compose files and its data are put back, and the containers are started again if they were running. They aren't made again: if its compose file has changed since that backup, choose **Compose Up** on the **Docker** page afterwards.

If the stack is no longer on this server, its files are put back and nothing is started. Choose **Compose Up** on the **Docker** page. If its project folder wasn't the Compose Manager plugin's own, add it there first.

## A virtual machine

1. Set **What to get back** to **A virtual machine** and choose it.
2. Choose the date, then **Restore**.

The VM is shut down and its disks are renamed to end in `.before-restore`, so there has to be room for both. Its disks, UEFI settings, TPM state and definition are put back, and it is started if it ran before or when it was backed up. If it doesn't shut down within 10 minutes, nothing is changed.

When the VM isn't on this server, or its definition from then has devices, folders or files of the server that it doesn't have now, the page lists those and asks first. A device passed through can be a different one on another server: look at the VM before you start it there.

Check that it works, then delete the `.before-restore` files.

To get files out of a VM's disk without going back to it, restore the disk into a folder and add it to a running VM as a second disk.

## The settings

For one setting that went wrong, set **What to get back** to **This server's settings** and **Get them back as** to **Chosen files, where they were**. Tick what you need, choose **Restore**, and restart the server afterwards, as most of them are only read at boot.

Leave the disk assignments out unless you know you need them. They say which disk is parity and which is data. Old ones, from before you changed a disk, can make Unraid write parity over a data disk.

## A dead boot device

You need a zip of the old boot device, and a new USB stick.

**If the server still runs**, set **What to get back** to **This server's settings**, **Get them back as** to **A new boot device (.zip)**, and choose **Download**. Untick **Include the disk assignments** if you changed disks since that backup; you then assign them all again.

**If it doesn't**, make the zip on another computer with restic and the recovery sheet:

```sh
restic -r /path/to/backups dump --tag unraid:settings --archive zip --target boot.zip latest:/boot /
```

If several servers back up there, add `--host` and the server's name as `restic snapshots` shows it.

This one always has the disk assignments in it.

Then:

1. Open the zip once, to see that it is whole.
2. Write the zip to the new stick with Unraid's USB Creator, as a local zip.
3. Start the server from it.
4. Before you start the array, look at **Main**. Every disk must be where it was, above all parity. Correct it now if it isn't.
5. Unraid ties the licence to the boot device. It asks you to move it to the new one under **Tools**, **Registration**.

The shares, users, containers and this plugin come back with the boot device. The data on the array and the pools was never on it.

## A whole new server

1. Make a new boot device as above, or install Unraid afresh, and start the array.
2. Install the plugin if it isn't there. Under **Destinations**, choose **Connect to Existing Backups** and fill in what the recovery sheet says.
3. Restore the shares, then the containers and the VMs.
