# The files that land on the server

`packaging/build.sh` copies this folder to `/usr/local/emhttp/plugins/<name>/`, replacing `@NAME@` with the name from `packaging/product.env`. `rc.plugin` goes to `/usr/local/etc/rc.d/rc.<name>`. This file stays behind.

| File | What |
|---|---|
| `Unrest.page` | The Unrest tab |
| `include/api.php` | Carries the page's requests to the daemon's socket |
| `event/*` | Run by emhttp when the array and Docker start and stop |
| `rc.plugin` | Starts, stops and restarts the daemon |
| `images/icon.svg` | The icon. `images/icon.png` is made from it at 128 pixels |

## What the page gives the app

```html
<div id="unrest" data-api="/plugins/unrest/include/api.php"
     data-csrf="…" data-theme="black" data-os-version="7.4.1"></div>
```

- The app is two files, `ui/app.js` (one module script, no other chunks) and `ui/app.css`, loaded with `autov()`. nginx caches what has `?v=` for ever, and a chunk loaded without it would outlive an update.
- Anything else in `ui/` is served from `/plugins/unrest/ui/`.
- `data-theme` is `black`, `white`, `azure` or `gray`. The webGui also puts `Theme--<name>` on `<html>`, with `Theme--sidebar` for azure and gray.
- The `csrf_token` and `NchanSubscriber` globals of the webGui are there too.
- When the daemon doesn't answer as the page is made, the page says so in place of the app, and loads again once it does. If it goes away later the app gets a 503 from the shim.

## Requests

| From the app | To the daemon |
|---|---|
| `GET api.php?path=/v1/…&query=…` | `GET /v1/…?…` |
| `POST api.php` with `csrf_token`, `method`, `path`, `query`, `body` | That method, with `X-Token-Checked: 1` |

`query` is one encoded string: `query=` + `encodeURIComponent('limit=20&kind=copy')`. `body` is JSON.

What comes back is the daemon's status, type, length, file name, content security policy and body. An answer that is neither JSON nor a download also gets the shim's own policy, which allows no script. Besides those:

| Answer | Why |
|---|---|
| 503, `application/problem+json`, type `problem:not-running` | The daemon isn't running |
| 502, the same, type `problem:interrupted` | It went away before it answered. A write may have been carried out |
| 400, the same, type `problem:invalid-request` | The path or query isn't one the shim carries |
| 200 with no body and no `Content-Type` (7.2), 403 with `{"error": "… csrf_token"}` (7.3 and later) | The webGui refused the token. The page has to be loaded again |
| 302 to `/login` | The session has ended |

A download that breaks off part way fails in the browser when the daemon had sent its `Content-Length`. Without one, nginx has no way to pass the failure on and the browser takes what came for the whole file.

A 204 also has no body, so tell a refused token by the 200.
