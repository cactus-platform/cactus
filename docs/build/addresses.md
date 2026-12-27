---
description: Readable paths, names below a wildcard domain, and domains of your own.
---

# Addresses

The functions of an environment answer at up to four addresses. `cactus environment show prod` lists those it has.

| Address | Needs |
|---|---|
| `https://cactus.example.com/run/<project id>/prod/hello` | nothing |
| `https://cactus.example.com/a/shop/prod/hello` | nothing. The project is a name or an id |
| `https://shop--prod.fn.example.com/hello` | a [wildcard domain](#a-wildcard-domain), set by an admin |
| `https://api.shop.example/hello` | a [domain of the project](#a-domain-of-your-own) |

They reach the same functions with the same access rules. The names in an address can change hands: after a project is
renamed or deleted, another one can take its name. Give services that must not notice an id or a domain.

Tags and previews have the first two: `/a/shop/v1.4.0/hello`, `/a/shop/preview/<owner>/<project name>/<pull request>/hello`.

## A wildcard domain

1. Choose a domain with nothing else on it, such as `fn.example.com`.
2. Send `*.fn.example.com` to Cactus in the DNS, with a certificate for the same name.
3. Set `functionsDomain: fn.example.com` in the [chart](../deploy/helm.md), or `CMAESTRO_FUNCTIONS_DOMAIN` without it.

Every environment then has `<project>--<environment>.fn.example.com`. The names of both have small letters, digits and
dashes, 63 characters together, and that of the environment has no `--`. Others, such as `My Shop`, keep their paths.

## A domain of your own

```sh
cactus domain add api.shop.example --env prod
```

```text
Add this record to your DNS:

  TXT  _cactus.api.shop.example  cactus-domain=J5X...

Then run cactus domain verify api.shop.example, and it leads to prod.
```

- The record shows that the domain is yours. A domain belongs to one project at a time.
- Also point the domain itself at Cactus, with a CNAME or an A record. The proxy in front of Cactus must accept the host
  and have its certificate: with the chart, an admin adds it to `ingress.domains`.
- `cactus domain add` again with another `--env` moves it. `cactus domain remove` ends it: do that before you give the
  domain up.
- An admin can skip the record with `--trust`, for names that only exist in your network.

A change is known everywhere after 5 seconds. It takes the right `cactus.v1.project.update`.

## What a host of its own changes

Below `/run` and `/a` functions share their origin with Cactus. A browser therefore gets their pages in a sandbox, and
their cookies are dropped. On a host of its own an environment has neither limit:

- **Pages** can use storage, cookies and their own scripts as usual.
- **Cookies** are kept, for that host alone: Cactus removes `Domain` from them.
- **Nothing of Cactus answers there.** `/api` is a function like any other. A host that leads nowhere is a 404.
- A page of another site cannot open a **WebSocket** that sends the cookies of this one. It gets a 403.

{% hint style="warning" %}
Names below one wildcard domain are the same *site* for browsers. `SameSite` cookies do not protect one of them from
another, and a script can set cookies for all. Give projects that do not trust one another domains of their own.
{% endhint %}

## Behind a proxy

Cactus goes by the `Host` header, so the proxy must pass it on unchanged.
