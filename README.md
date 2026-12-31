# XDPanel

A small panel for Xray's **XDRIVE** transport: VLESS (with VLESS Encryption and Mux) carried through a Google Drive folder. The client and the server only talk to Google's API, so the server needs no open port for users and no middle server; it only has to be outside the filtered network and online.

* One-line install over SSH, an SSH menu (`xdpanel`) and a web panel (English / فارسی).
* Its own Xray (`/usr/local/lib/xdpanel/xray`), config (`/etc/xdpanel`) and services (`xdpanel`, `xdpanel-xray`), so it can sit next to XRay One or any other panel without touching it.
* Google sign-in from the panel (sign-in link, device code, or a pasted refresh token); the shared Drive folder is made for you.
* Clients with quota, last day, traffic, a full JSON config (file, copy, QR) and a JSON subscription link.

## Install

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/sahand363/xdpanel/main/install.sh)
```

The installer prints the panel link, username and password, installs the latest Xray for the panel and opens the menu. Run `xdpanel` any time to see the link again.

## Set up

1. **Google app.** Use a separate Google account. At console.cloud.google.com: create a project and enable the Google Drive API. In *Google Auth Platform → Branding* set the app name, support email and developer contact, leave the logo empty, and fill in a home page, privacy policy and terms link plus the authorized domain (ready-made pages are in [`docs/`](docs/); host them with GitHub Pages from `/docs`). Then *Audience → Publish app* (in Testing mode Google ends the sign-in after 7 days). Finally *Clients → Create client*: *Desktop app* (sign-in link) or *TVs and Limited Input devices* (device code).
2. **Panel → Google Drive.** Paste the client ID and secret and sign in. After you allow access the browser lands on a `127.0.0.1` page that does not load: copy that whole address into the panel. The folder is created.
3. **Panel → Clients.** Add a client and give them the config (QR or file). In v2rayNG: `+` → Import custom config. In v2rayN: Configuration → Add custom config.

**Full step-by-step guide in Persian:** [xdpanel.sahandstudio.online/guide-fa.html](https://xdpanel.sahandstudio.online/guide-fa.html) (also linked inside the panel; source in `docs/guide-fa.html`).

**راهنمای کامل فارسی:** [xdpanel.sahandstudio.online/guide-fa.html](https://xdpanel.sahandstudio.online/guide-fa.html) — داخل پنل هم در بخش گوگل درایو دکمه‌اش هست.

## Know before you share

* Every client config contains the Google Drive keys. Share only with people you trust.
* Latency is high; browsing and messaging work, calls and games suffer.
* Google limits requests per account.
* Signing in to Google again in the panel issues a new key: give every client a fresh config afterwards.
* Clients must run the **same Xray version** as the server (check *Settings → Xray*; install a specific version there or with `xdpanel install-xray 26.12.22`).

## Commands

```
xdpanel                 SSH menu
xdpanel install-xray [VERSION]
xdpanel update          update XDPanel
xdpanel backup [FILE]   /  xdpanel restore FILE
xdpanel uninstall
```

MIT license. The panel's look and the SSL code come from [XRay One](https://github.com/sahand363/xrayone).
