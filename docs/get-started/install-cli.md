---
description: Install the cactus command and connect it to a platform.
---

# Install the CLI

`cactus` is one program without dependencies. It lives in the
[saguaro](https://github.com/cactus-platform/saguaro) repository.

{% tabs %}
{% tab title="Download" %}
Take the archive for your system from the [releases](https://github.com/cactus-platform/saguaro/releases),
unpack it and put `cactus` on your `PATH`:

```sh
tar -xzf cactus_*.tar.gz cactus
sudo mv cactus /usr/local/bin/
cactus version
```
{% endtab %}

{% tab title="Build" %}
With Go 1.25 or later:

```sh
git clone https://github.com/cactus-platform/saguaro
cd saguaro/cli
go build -o cactus ./cmd/cactus
```
{% endtab %}

{% tab title="From this repository" %}
`devtools/cli.sh` downloads the version that the repository is tested with, checks it, and prints its path:

```sh
devtools/cli.sh
export PATH="$PWD/bin:$PATH"
```
{% endtab %}
{% endtabs %}

## Connect

You need the address of a Cactus platform and a token. An administrator gives you one, or you
[run Cactus locally](run-locally.md) and use the token it creates.

```sh
cactus login --api https://cactus.example.com    # asks for the token
cactus me                                        # who you are, and your rights
```

`login` keeps a profile per platform. The token is stored as plain text in `~/.config/cactus/config.json`,
which only you can read.

For scripts and CI, use variables instead:

```sh
export CACTUS_API=https://cactus.example.com
export CACTUS_TOKEN=cact_...
```

The options `--api` and `--token` win over the variables, and the variables over the profile.

## Complete commands with Tab

```sh
cactus completion zsh --help     # or bash, fish, powershell
```

Next: [your first function](first-function.md). All commands are in the [CLI reference](../reference/cli.md), and [Saguaro](https://docs.cactus.bluepelicansoft.com/saguaro) tells how to keep
several versions, use it in CI, and call the API from Go.
