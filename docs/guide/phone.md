# cairn on your phone

Use cairn web from your phone over Tailscale. Nothing is opened to the internet: only devices
signed in to your tailnet can reach it.

## Set up (4 steps)

1. **Tailscale on both.** Install it on the laptop and the phone, sign in to the same account, and
   turn on HTTPS for the tailnet (https://login.tailscale.com/admin/dns).
2. **Keep cairn web running.** `cairn web service install` runs it as a user service on a fixed
   port (set one first with `cairn settings ui.web.port 7777` if asked).
3. **Publish it.** `cairn web phone` runs `tailscale serve`, saves `ui.web.origin` and prints a
   web address and a pairing code like `123 456`. It asks before it changes anything (`--yes`
   skips the question).
4. **Open it on the phone.** Go to the address, type the code, and you are signed in. Then use
   "Add to Home Screen" so it opens like an app.

The code works once, for 5 minutes and 5 tries. Run `cairn web pair` for a new one.

To stop: `cairn web phone --off` (stops serving and removes `ui.web.origin`).

## Keep the laptop awake

A sleeping laptop cannot answer. On Linux, closing the lid usually suspends it. `cairn web phone`
warns you if so. To fix it, put this in `/etc/systemd/logind.conf` (cairn never edits it for you),
then run `sudo systemctl restart systemd-logind`:

```
HandleLidSwitch=ignore
HandleLidSwitchExternalPower=ignore
```

On a Mac, run `caffeinate -s` in a terminal (it keeps the Mac awake while plugged in).

## Notifications

To get a push when an agent needs you, set `notify.url` (for example an ntfy topic) and keep
`cairn agent watch` running (`cairn agent watch install` starts it at login). `cairn web phone`
tells you whether it is running.

## Security

- Only your tailnet can reach the address; `tailscale serve` is not Funnel, so it is not public.
- The pairing code gives the phone a cookie. Without the cookie the page answers 401.
- Every action keeps the usual checks (Host, Origin, CSRF). Start the web with `--read-only` if
  you only want to look from the phone.
- Lost phone: remove it from the tailnet in the Tailscale admin page, or run `cairn web phone --off`.
