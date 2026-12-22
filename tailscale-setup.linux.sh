#!/usr/bin/env bash
# Put PC-linux on the tailnet (the one the macmini is on, 100.113.180.3,
# signed in as hola@grillermo.com through Pocket ID).
#
# Safe to re-run: every step checks before it acts. Needs sudo (asks for the
# password once) and, the first time, a browser to approve the login URL that
# `tailscale up` prints.
#
#   ~/c/server/tailscale-setup.linux.sh
set -euo pipefail

me=$(id -un)

step() { printf '\n==> %s\n' "$*"; }

step "Package"
if pacman -Q tailscale >/dev/null 2>&1; then
	echo "tailscale already installed: $(pacman -Q tailscale)"
else
	sudo pacman -S --needed --noconfirm tailscale
fi

step "tailscaled service"
sudo systemctl enable --now tailscaled
systemctl is-active tailscaled

# ufw denies incoming by default, which would hide every PC service from the
# tailnet. Tailnet peers are already authenticated, so trust the interface.
step "Firewall (ufw)"
if command -v ufw >/dev/null && sudo ufw status | grep -q '^Status: active'; then
	if sudo ufw status | grep -q 'on tailscale0'; then
		echo "ufw already allows tailscale0"
	else
		sudo ufw allow in on tailscale0 comment 'tailnet'
	fi
else
	echo "ufw not active; nothing to do"
fi

step "Log in / bring up"
# --operator lets $me run `tailscale up/down/set` later without sudo.
# --accept-dns lets MagicDNS names (macmini, iphone175...) resolve through
# systemd-resolved, which this machine already uses.
if tailscale status >/dev/null 2>&1; then
	echo "already logged in"
	sudo tailscale set --operator="$me"
else
	sudo tailscale up --operator="$me" --hostname=pc --accept-dns=true
fi

step "Result"
tailscale ip -4
tailscale status
