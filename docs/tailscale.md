# Tailscale

One tailnet, signed in as `hola@grillermo.com` (custom OIDC through Pocket ID,
`id.grillermo.com`; the WebFinger answer lives in the `:80` block of the Caddyfile).

| Machine   | Tailscale IP    | How it is set up |
|-----------|-----------------|------------------|
| macmini   | 100.113.180.3   | Tailscale.app; Caddy serves claudio on `100.113.180.3:4610` |
| immunemac | 100.88.158.109  | Tailscale.app |
| PC-linux  | 100.88.253.119  | `./tailscale-setup.linux.sh`; will serve claudio (`~/c/claudio/docs/server-move.md`) |

## PC-linux

```bash
~/c/server/tailscale-setup.linux.sh
```

Installs the `tailscale` package, enables `tailscaled`, lets ufw accept traffic
on `tailscale0`, then runs `tailscale up --operator=$USER --hostname=pc
--accept-dns=true` and prints the login URL to approve. Safe to re-run.
