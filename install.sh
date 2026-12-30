#!/usr/bin/env bash
# XDPanel installer: installs the panel with a free random port, a secret
# path and a random password, installs its own Xray (separate from any Xray
# or panel already on the server), then opens the SSH menu.
#   bash <(curl -fsSL https://raw.githubusercontent.com/sahand363/xdpanel/main/install.sh)
set -euo pipefail
REPO="sahand363/xdpanel"
BIN=/usr/local/bin/xdpanel
[ "$(id -u)" -eq 0 ] || { echo "Run as root"; exit 1; }
command -v systemctl >/dev/null || { echo "systemd is required"; exit 1; }
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "Unsupported architecture: $(uname -m)"; exit 1 ;;
esac
VER="${1:-latest}"
if [ "$VER" = "latest" ]; then BASE="https://github.com/$REPO/releases/latest/download"
else BASE="https://github.com/$REPO/releases/download/$VER"; fi

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
echo "Downloading XDPanel ($ARCH)..."
curl -fsSL "$BASE/xdpanel-linux-$ARCH" -o "$TMP/xdpanel-linux-$ARCH"
curl -fsSL "$BASE/SHA256SUMS" -o "$TMP/SHA256SUMS"
(cd "$TMP" && grep " xdpanel-linux-$ARCH\$" SHA256SUMS | sha256sum -c --quiet -) || { echo "Checksum mismatch"; exit 1; }
install -m 755 "$TMP/xdpanel-linux-$ARCH" "$BIN"

cat > /etc/systemd/system/xdpanel.service <<'UNIT'
[Unit]
Description=XDPanel web panel (XDRIVE over Google Drive)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/xdpanel serve
Restart=always
RestartSec=3
Environment=XDPANEL_DIR=/etc/xdpanel

[Install]
WantedBy=multi-user.target
UNIT

cat > /etc/systemd/system/xdpanel-xray.service <<'UNIT'
[Unit]
Description=XDPanel's own Xray (XDRIVE)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/lib/xdpanel/xray run -c /etc/xdpanel/xray.json
Restart=on-failure
RestartSec=5
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
"$BIN" init
if [ ! -x /usr/local/lib/xdpanel/xray ]; then
  echo "Installing the latest Xray for XDPanel (in /usr/local/lib/xdpanel, separate from any other Xray)..."
  "$BIN" install-xray || echo "Xray install failed; try again from the menu: 6) Install / update Xray."
fi
systemctl enable xdpanel >/dev/null 2>&1
systemctl restart xdpanel
echo
echo "Next: open the panel link above, then Google Drive tab, then Clients."
if { : </dev/tty; } 2>/dev/null; then
  "$BIN" menu </dev/tty || true
fi
