# cairn on your phone

Use cairn web from your phone over Tailscale. Nothing is opened to the internet: only devices
signed in to your tailnet can reach it.

## Set up (4 steps)

1. **Tailscale on both.** Install it on the laptop and the phone, sign in to the same account, and
   turn on HTTPS for the tailnet (https://login.tailscale.com/admin/dns). On a Mac, cairn needs the
   `tailscale` command: in Tailscale.app open Settings → "Install CLI" (or install it with
   `brew install tailscale`).
2. **Keep cairn web running.** `cairn web service install` runs it as a user service on
   127.0.0.1:7878 (or on `ui.web.port`, if you set one).
3. **Publish it.** `cairn web phone` runs `tailscale serve` to the service's port, saves
   `ui.web.origin`, restarts the web service so it reads the new setting, and prints a web address
   and a pairing code like `123 456`. It lists every step and asks before it changes anything
   (`--yes` skips the question). Without the service it says so: restart a running `cairn web`
   yourself.
4. **Open it on the phone and pair.**
   - **iPhone (Safari):** open the address, use Share → "Add to Home Screen" **first**, then open
     cairn from the new icon and enter the code there. A Home Screen app does not share Safari's
     cookies, so a code entered in Safari does not sign the icon in. If the code has expired by
     then, run `cairn web pair` on the laptop for a new one.
   - **Android (Chrome):** open the address, enter the code, then "Add to Home screen" (or
     "Install app"). The installed app shares Chrome's cookies, so it stays signed in.

The code works once, for 5 minutes and 5 tries. Run `cairn web pair` for a new one.

To stop: `cairn web phone --off` (stops serving, removes `ui.web.origin` and restarts the web
service).

## Keep the laptop awake

A sleeping laptop cannot answer. On Linux, closing the lid usually suspends it. `cairn web phone`
warns you if so. To fix it, put this in `/etc/systemd/logind.conf` (cairn never edits it for you),
then run `sudo systemctl restart systemd-logind`:

```
HandleLidSwitch=ignore
HandleLidSwitchExternalPower=ignore
```

On a Mac, closing the lid sleeps it even with `caffeinate -s` running (that only stops idle
sleep). Keep the lid open and run `caffeinate -s` (plugged in), or use clamshell mode: power
adapter, external display, keyboard and mouse connected.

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
  The phone's cookie is the kept token, which never changes on its own: to sign every browser out,
  delete `<state>/web/token` (`~/.local/state/cairn/web/token` on Linux and macOS, or under
  `$XDG_STATE_HOME/cairn` if you set it) and restart the web service
  (`systemctl --user restart cairn-web.service`; on a Mac
  `launchctl kickstart -k gui/$(id -u)/io.github.mrqwer.cairn.web`). Then pair your other devices
  again.
