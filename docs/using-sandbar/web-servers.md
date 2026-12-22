# Open a web server in your browser

When you start a web server in a VM, such as a DDEV site, `npm run dev` or `python3 -m http.server`, you can open it in your workstation's browser. How depends on where the VM runs:

| The VM runs on | Open the server at |
| --- | --- |
| Your own machine | `http://localhost:PORT`, with no setup. See [VMs on your machine](#vms-on-your-machine). |
| A Proxmox VE host | The VM's own address on your network. See [VMs on Proxmox VE](#vms-on-proxmox-ve). |
| Another machine over SSH | A tunnel you start. See [VMs on another machine over SSH](#vms-on-another-machine-over-ssh). |

## VMs on your machine

[Lima](https://lima-vm.io/), which runs the VM, forwards every TCP port a program listens on in the VM to the same port on your workstation. Start a server in the VM:

```console
$ python3 -m http.server 8000
```

Then open `http://localhost:8000` in your browser.

The forwarded ports listen only on `127.0.0.1`, so other machines on your network can't reach them.

!!! warning "Pages from a VM can reach services on your workstation"
    sandbar treats everything in a VM as untrusted, because an agent works there without your approval for each command, and the code it writes or installs hasn't been reviewed. A page the VM serves, including its JavaScript, runs in your browser from `127.0.0.1`, the same address as services on your workstation. The VM also decides which ports are forwarded: any program in it that listens on a port gets that port on your workstation, unless a program on your workstation already uses it.

    Opening a page from a VM means:

    - **It can send requests to services on your workstation.** Your browser stops it from reading the responses, unless the service allows that, but the requests still arrive. A local service that changes something when it gets a request, without asking for a password or token, can be made to do so.
    - **It shares cookies with services at `127.0.0.1`.** Browsers share cookies across every port on the same host name. If you sign in to a local tool at `127.0.0.1`, the browser sends that tool's session cookie with the VM page's requests, and the page's JavaScript can read it unless the tool marked it `HttpOnly`. Cookies for other names, such as `localhost` or `*.ddev.site`, are kept separate.

    Don't count on a service only listening on localhost to protect it from the agent in a VM. Give it authentication, or don't run it while an agent is working in a VM. See the [security model](../background/security-model.md).

On a Linux workstation, Lima can't forward ports below 1024, such as 80 and 443. It skips them, and sandbar shows no error. macOS doesn't have this limit. Use a port of 1024 or higher on Linux.

### DDEV sites

On macOS, DDEV sites work with no changes. Run `ddev start` in the VM and open the URL it prints, such as `https://mysite.ddev.site`. `*.ddev.site` names point to `127.0.0.1`, where Lima forwards DDEV's ports 80 and 443.

On a Linux workstation, move DDEV's router to ports above 1024. We recommend this over changing your workstation, because it works the same on every machine. Run this in the VM:

```console
$ ddev config global --router-http-port=8080 --router-https-port=8443
$ ddev restart
```

Then open the site with the port, for example `https://mysite.ddev.site:8443`. If you'd rather keep the default ports, let unprivileged programs on your workstation use ports from 80 up:

```console
$ sudo sysctl net.ipv4.ip_unprivileged_port_start=80
```

Add the setting to a file in `/etc/sysctl.d/` to keep it after a restart.

Use the same router ports on a Mac when a DDEV project on the Mac already uses ports 80 and 443.

### Trust DDEV's certificate

DDEV creates its HTTPS certificates inside the VM, so your browser warns that the connection isn't private. You can continue past the warning. To stop the warning, trust the VM's certificate authority on your workstation:

1. In the VM, run `mkcert -CAROOT`. It prints the folder that holds `rootCA.pem`.
2. Copy `rootCA.pem` to your workstation: press `g` on the VM's tile. See [Download a file or folder](files.md#download-a-file-or-folder).
3. Add it to your operating system's or browser's trusted certificates.

Each VM has its own certificate authority, so repeat this for each VM. Trust only VMs you use for your own work: a VM that holds a trusted certificate authority can create certificates your browser accepts for any site.

When you delete a VM, or reset it without keeping the whole home folder, its certificate authority stays trusted on your workstation. Remove it yourself from wherever you added it: look for a certificate whose name starts with `mkcert <user>@<hostname>`, with the VM's user and hostname. Firefox keeps its own list, so check there too if you added it to Firefox.

!!! note
    A reset that keeps the whole home folder keeps the same certificate authority, so leave it trusted. Any other reset creates a new one, which you trust the same way.

## VMs on Proxmox VE

A VM on Proxmox VE has its own address on your network, the same one sandbar connects to. Ports aren't forwarded, so open `http://<VM address>:PORT` from any machine that can reach that network. Ports 80 and 443 work too.

To find the VM's address, open a shell in it and run:

```console
$ hostname -I
```

Two things differ from a VM on your machine:

- **Anyone on that network can reach the VM's ports**, not only you. Run Proxmox VE VMs on a network you control. See the [Security model](../background/security-model.md).
- **`*.ddev.site` names don't reach the VM**, because they point to `127.0.0.1`. Add a line to `/etc/hosts` on your workstation that points the site's name at the VM's address, or use `ddev share` as described below.

## VMs on another machine over SSH

On a VM that runs on another machine over SSH, Lima forwards ports to `127.0.0.1` on that machine, not on yours. sandbar doesn't forward them on to your workstation for you.

We recommend [cloudflared](https://github.com/cloudflare/cloudflared), which is installed in every VM. It gives you a public URL without a Cloudflare account or any setup. Run it in the VM:

```console
$ cloudflared tunnel --url http://localhost:3000
```

It prints a random `https://….trycloudflare.com` URL that works from any browser while the command runs. This is a Cloudflare [Quick Tunnel](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/do-more-with-tunnels/trycloudflare/), meant for testing, not hosting.

For a DDEV site, use [`ddev share`](https://docs.ddev.com/en/stable/users/topics/sharing/) instead, which sets up the tunnel so DDEV's router recognizes the site:

```console
$ ddev share --provider=cloudflared
```

!!! warning "A quick tunnel is a public URL"
    Anyone who has the URL can reach the server, with no sign-in. Don't leave a tunnel running when you're not using it, and remember that an agent may have written what the server shows.

cloudflared also works on a VM on your machine, when you want to show your work to someone else.

### Use an SSH tunnel instead

For a private connection with no public URL, forward a port with SSH. Use the host, port, user and key from your [connection profile](../reference/profiles.md):

```console
$ ssh -N -L 8443:127.0.0.1:8443 -p <port> -i <identity_path> <user>@<host>
```

While it runs, `localhost:8443` on your workstation reaches port 8443 on the other machine, where Lima forwards the VM's port 8443. With DDEV's router on ports 8080 and 8443, as in [DDEV sites](#ddev-sites), `https://mysite.ddev.site:8443` then opens in your browser.

If the other machine runs Linux, Lima there can't forward ports below 1024 either, so move DDEV's router to ports above 1024 first. A Mac doesn't have this limit. Each `-L` forwards one port, and the forward stops when the `ssh` command does.

## Related

- [Edit files in VS Code in your browser](vscode.md): sandbar starts and connects this one for you.
- [Quickstart: a Drupal site with DDEV](../getting-started/quickstart.md): a DDEV site in your browser, step by step.
- [Run VMs on another machine](../advanced/connection-profiles.md): VMs on another machine or on Proxmox VE.
- [Security model](../background/security-model.md): which ports a VM exposes, and to whom.
