# The recovery key

Everything is encrypted before it leaves the server, with a key for each destination. **Without that key nobody can read the backups, including you, and nobody can get it back for you.**

It looks like this:

```
K7QM 2XVD 9RTA HW4F 6NPC JY3E ZB8S 5LGU
```

Small letters and missing spaces don't matter when you type it into the plugin. In restic itself they do: type it with capitals and spaces, as printed. It has no 0, 1, I or O, so there is nothing to mix up.

You can also choose your own passphrase, of 20 characters or more.

## Keep it away from the server

Every new destination has its own key, and each has to be saved somewhere other than the server. The server has the keys too, and so does a backup of its settings, but that backup can't be opened without the key inside it. On the day the server is gone, only a key kept elsewhere helps:

- **Print Recovery Sheet** makes a page with the key, where the backups are and how to open them, with the storage's keys if it is S3. Keep it where you keep other papers that matter.
- A password manager works too, if it isn't one that runs on this server.

Anyone who has the sheet can read your backups.

## Seeing it again

**Destinations**, choose the destination, then **Recovery Sheet**.

## If you lose it

While the server still runs, print the sheet again. If the server and the key are both gone, the backups at that destination can't be opened by any means.

If someone else has seen it, add a new destination, which gets a new key, back up there, and remove the old one with what is stored in it.
