<!-- sandbar-pr-binaries -->
## Try this pull request

Download the build for your computer, unpack it and run it from its folder. These are unsigned test builds that CI made from this pull request, not a release.

Built from commit [`{{SHORT_SHA}}`]({{COMMIT_URL}}) at {{BUILT_AT}} ([workflow run]({{RUN_URL}})). `sandbar version` prints `{{VERSION}}`.

| Your computer | OS | Architecture | Download |
| --- | --- | --- | --- |
| Mac with Apple silicon (M1 or later) | macOS | arm64 | [sandbar_{{VERSION}}_darwin_arm64.tar.gz]({{URL_DARWIN_ARM64}}) |
| Mac with an Intel processor | macOS | amd64 | [sandbar_{{VERSION}}_darwin_amd64.tar.gz]({{URL_DARWIN_AMD64}}) |
| Linux on x86-64 (Intel or AMD) | Linux | amd64 | [sandbar_{{VERSION}}_linux_amd64.tar.gz]({{URL_LINUX_AMD64}}) |
| Linux on ARM64 | Linux | arm64 | [sandbar_{{VERSION}}_linux_arm64.tar.gz]({{URL_LINUX_ARM64}}) |

To find your Mac's processor, open the Apple menu > *About This Mac*. *Chip* shows Apple M1 or later on Apple silicon, and *Processor* shows Intel on an Intel Mac. On Linux, run `uname -m`: `x86_64` means amd64, and `aarch64` or `arm64` means arm64.

Downloads need a GitHub login and expire 14 days after the build. To get a new build, push a commit or re-run the workflow.

### macOS

Download the file from the table. Then run these commands in Terminal. They are for Apple silicon; on an Intel Mac, replace `arm64` with `amd64`.

```bash
mkdir sandbar-{{VERSION}}
tar -xzf ~/Downloads/sandbar_{{VERSION}}_darwin_arm64.tar.gz -C sandbar-{{VERSION}}
xattr -dr com.apple.quarantine sandbar-{{VERSION}}
./sandbar-{{VERSION}}/sandbar version
```

The build isn't signed, and macOS doesn't run an unsigned program downloaded through a browser until you remove its quarantine flag. That is what the `xattr` command does. If it prints `No such xattr`, you can ignore it.

If your browser unpacked the download into a folder, skip the `mkdir` and `tar` commands, and use that folder in the last two.

### Linux

Download the file from the table. Then run these commands. They are for x86-64; on ARM64, replace `amd64` with `arm64`.

```bash
mkdir sandbar-{{VERSION}}
tar -xzf ~/Downloads/sandbar_{{VERSION}}_linux_amd64.tar.gz -C sandbar-{{VERSION}}
./sandbar-{{VERSION}}/sandbar version
```

If the last command reports *Permission denied*, run `chmod +x sandbar-{{VERSION}}/sandbar` and try again.

### Before you use it

- Run it from its folder, as above, and leave your installed sandbar in place.
- It uses the same profiles, VM records and secrets as your installed sandbar, and acts on the same VMs. A reset or a delete in this build changes your real VMs.
- To run VMs on this computer, you need Lima. On macOS, run `brew install lima`. On Linux, install Lima and make sure your user can open `/dev/kvm`. See [Install sandbar](https://lullabot.github.io/sandbar/latest/getting-started/installation/).
- New VMs use the published base image, so changes this pull request makes to the base image's Ansible roles aren't included. Changes to the setup that runs on each new VM are.
