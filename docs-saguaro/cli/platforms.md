---
description: Log in to one or more platforms, and know which project a command works on.
---

# Platforms and tokens

```sh
cactus login --api https://cactus.example.com    # asks for the token
cactus me                                        # who you are, and your rights
```

An administrator gives you the first token. With it you can make more, one per machine, and end them one by one:

```sh
cactus me token --name laptop --expires-in 720h
cactus me tokens
cactus me revoke <id>
```

`cactus logout` only forgets the token here. It stays valid until it is revoked.

## Several platforms

Each login is a **profile**.

```sh
cactus profile list
cactus profile use staging            # from now on
cactus --profile staging status       # for one command
```

## What comes first

1. `--api`, `--token` and `--profile`
2. `$CACTUS_API`, `$CACTUS_TOKEN` and `$CACTUS_PROFILE`
3. the profile in use
4. `http://localhost:8080`

The token of a profile is only sent to the platform of that profile, also when `--api` names another.

{% hint style="warning" %}
Tokens are kept as plain text in `~/.config/cactus/config.json`, or below `$XDG_CONFIG_HOME`. Only you can read the file.
{% endhint %}

## Which project

A command works on the first of these:

1. `--project`, a name or an id
2. the id in the `.cactus-project` file of the directory, which the first deploy writes
3. the project of `cactus project use`, which is kept per platform. The command says so when it uses it

```sh
cactus project use shop --env staging    # from any directory
cactus project use                       # show it
cactus project use --clear
```

`deploy`, `env retire`, `settings`, `limit` and `project delete` never use the third, because a mistake there costs more.

A `.cactus-project` file belongs to one platform. Give `--project` when you use another.
