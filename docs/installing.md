# Installing

You need Unraid 7.2.0 or later, and a pool or an array disk with some room for the plugin's history and working files.

In the webGui, open **Plugins**, then **Install Plugin**, paste the address of the `.plg` file and choose **Install**. An **Unrest** tab appears in the menu.

The plugin downloads two files to the boot device: its own package, and restic from restic's release page. Both are checked against a hash before they are used. Unraid installs from those two files at every boot, so the server doesn't need the internet to start.

## Updating

**Plugins** shows when there is a new version. An update stops a backup that is running and starts it again afterwards. What was already stored is not sent twice.

## Removing

**Plugins**, then **Remove**. This keeps:

- your backups, wherever they are
- the settings and the recovery keys, in `/boot/config/plugins/unrest`
- the history and restic's cache, in the data folder you chose at setup

Installing again carries on where you left off. If you delete the first folder, the recovery keys go with it, so make sure you have them written down. The data folder can be deleted at any time.

## When the tab says the service isn't running

Open the Terminal and run:

```sh
/usr/local/etc/rc.d/rc.unrest restart
```

If that doesn't help, open **Tools**, **System Log** and look for lines with `unrest`.

## When the page says the settings can't be read

What you set up is in one file on the boot device, `/boot/config/plugins/unrest/config.json`. A failing USB stick or a power cut can damage it. The plugin then stops making backups and doesn't write over the file. The backups already made are safe, and so are the recovery keys, which are in the `secrets` folder beside it.

`config.json.damaged` is a copy the plugin made of the file as it found it. Nothing uses it. Keep it until all is well again, as someone may be able to read your settings from it, and then delete it.

**If you have a good copy of `config.json`**, from a backup of the boot device, put it in that folder in place of the damaged one. The page comes back by itself. To get it from one of the plugin's own backups while the plugin can't, use [restic](plain-restic.md):

```sh
restic -r /path/to/backups dump --tag unraid:settings latest /boot/config/plugins/unrest/config.json > config.json
```

**If you have none**, set up anew:

1. Copy the whole folder `/boot/config/plugins/unrest` to a share or another computer. It holds your recovery keys, so don't skip this and don't leave it where others can read it.
2. On the server, delete `config.json`, `config.json.damaged` and the `secrets` folder.
3. Restart the server.
4. Under **Destinations**, choose **Connect to Existing Backups** for each one, with its key. The keys are in the copy, in `secrets/destinations/<name>/key`. Then add your backup jobs again.

If it happens twice, replace the boot device.

When the page says the file was **made by a newer release**, nothing is damaged: update the plugin.

## Unraid Connect

Unraid Connect's flash backup sends `/boot/config` to Unraid's cloud without encryption. The plugin tells it to leave the recovery keys out. If you used Connect together with an earlier copy of these keys, the page says so: deactivate the flash backup, delete the cloud copy, and activate it again.
