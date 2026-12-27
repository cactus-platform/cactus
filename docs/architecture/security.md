---
description: What Cactus trusts, what it isolates, and what it does not protect against.
---

# Security boundaries

Code of functions is treated as **untrusted**. People with a role on a project are trusted with that project only.

```mermaid
flowchart LR
  subgraph out["Not trusted"]
    caller["Callers"]
    fn["Function code"]
    build["Build steps"]
  end
  subgraph in["Trusted"]
    api["API"]
    data["Postgres, OpenBao, SeaweedFS"]
  end
  caller -->|"token, or public"| api
  fn -->|"pass"| api
  api --> data
  api -->|"isolated"| fn
  api -->|"isolated"| build
```

## An instance

| | Docker | Kubernetes |
|---|---|---|
| Linux capabilities | all dropped | all dropped |
| Gain privileges | refused | refused |
| User | not root for Node.js and Go. **Root inside the container for Python** | 65534, enforced |
| Processes | 256 at most | the cluster's limit |
| Service account | | no token mounted |
| Seccomp | Docker's default | `RuntimeDefault` |
| Network | none by default | denied by default |

On Kubernetes, the namespace enforces the *restricted* Pod Security profile. Instances share the kernel of their node: this is container isolation, not virtual machines.

## Networks

| `network` | Internet | Cactus API | The rest of the cluster |
|---|---|---|---|
| `isolated` | no | no | no |
| `cactus` | no | yes | no |
| `full` | yes | yes | no |

With Docker, `cactus` also reaches the internet unless `CMAESTRO_FUNCTIONS_NETWORK` is set. The API warns about it at start.

## Secrets

- Only OpenBao stores values. A release holds references.
- A project can only refer to paths below its own id.
- On Kubernetes, values reach a pod in a Secret that is deleted with it.
- Values are replaced by `***` in logs and errors. A function can still send a secret somewhere, if it has a network.

## Tokens

Only the SHA-256 of a token is stored. Functions never receive the token of their caller, only a short-lived [pass](../access.md#the-pass).

## Known weak points

- The [builder](../deploy/production.md#the-builder) is privileged.
- The registry has no authentication.
- With the Docker sandbox, Python functions run as root inside their container. Use pods for code you do not trust.
- With the default chart, OpenBao's unseal key is in a Kubernetes Secret.
- The admin token cannot be limited. Keep it out of daily use.
- Names below one [wildcard domain](../build/addresses.md#a-wildcard-domain) are one site for browsers.
- Any function with `visibility: public`, the default, is open to whoever reaches the API.

[Access control](../access.md#threats-considered) lists the threats that identities and scopes answer.
