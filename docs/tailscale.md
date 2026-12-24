# Tailscale

One tailnet, signed in as `hola@grillermo.com` (custom OIDC through Pocket ID,
`id.grillermo.com`; the WebFinger answer lives in the `:80` block of the Caddyfile).

| Machine   | Tailscale IP    | How it is set up |
|-----------|-----------------|------------------|
| macmini   | 100.113.180.3   | Tailscale.app; Caddy forwards `100.113.180.3:4610` to claudio on the PC, temporarily |
| immunemac | 100.88.158.109  | Tailscale.app |
| PC-linux  | 100.88.253.119  | `./tailscale-setup.linux.sh`; serves claudio on `192.168.1.3:4610`, shared as the subnet route `192.168.1.3/32` (`tailscale set --advertise-routes`, approved in the admin console) |

## PC-linux

```bash
~/c/server/tailscale-setup.linux.sh
```

Installs the `tailscale` package, enables `tailscaled`, lets ufw accept traffic
on `tailscale0`, then runs `tailscale up --operator=$USER --hostname=pc
--accept-dns=true` and prints the login URL to approve. Safe to re-run.
