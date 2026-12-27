---
description: Install cactus with Graft, keep several versions, and complete commands with Tab.
---

# Install and update

{% tabs %}
{% tab title="macOS and Linux" %}
```sh
curl -fsSL https://raw.githubusercontent.com/cactus-platform/graft/main/install.sh | sh
cactus version
```

This puts `cactus` in `~/.local/bin`, or in `$CACTUS_INSTALL_DIR`, and installs the latest version.
{% endtab %}

{% tab title="Windows" %}
1. Download the archive for your system from the [releases of Graft](https://github.com/cactus-platform/graft/releases/latest).
2. Put the `cactus.exe` in it on your `PATH`.
3. Run `cactus update`.
{% endtab %}

{% tab title="Without Graft" %}
Take one version from the [releases of Saguaro](https://github.com/cactus-platform/saguaro/releases), unpack it, and put
`cactus` on your `PATH`. The commands below, which change the version, are part of Graft.
{% endtab %}
{% endtabs %}

If an older `cactus` is in another folder, such as `/usr/local/bin`, remove it there. Your profiles stay.

## Versions

[Graft](https://github.com/cactus-platform/graft) keeps versions side by side, so that you can go back, or use another one per platform.

| Command | Does |
|---|---|
| `cactus update` | installs the latest version and uses it |
| `cactus update 1.3.0` | installs this one; `1.3` is the newest that begins with it |
| `cactus use 1.3.0` | goes back to one that is installed |
| `cactus versions` | lists the installed ones; `--remote` the released ones |
| `cactus uninstall 1.3.0` | removes one that nothing uses |
| `cactus update graft` | updates Graft itself |

For one platform only, add its profile:

```sh
cactus update --from-api --profile staging    # what this platform recommends
cactus use default --profile staging          # the usual version again
```

`$CACTUS_VERSION` wins over both, for a single command or a CI job.

## Complete commands with Tab

```sh
cactus completion zsh --help     # or bash, fish, powershell
```

It completes commands, and also the names of your projects, environments and functions.

Next: [connect to a platform](platforms.md).
