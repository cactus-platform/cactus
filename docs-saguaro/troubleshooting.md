---
description: What messages of cactus mean, and what to do.
---

# Troubleshooting

| What happens | Why, and what to do |
|---|---|
| `connection refused` on `localhost:8080` | no platform is chosen. `cactus login --api <url>`, or set `CACTUS_API` |
| 401 | the token is missing, wrong, expired or revoked. `cactus login` again |
| 403 | you lack a right. `cactus me` shows yours, and `cactus access check <action> <project>` says why |
| the platform must be upgraded | it is older than the command line. Go back with `cactus update --from-api --profile <name>` |
| a command works on another project | `cactus project use` shows the one that is remembered. `--project` always wins |
| `deploy` makes a new project | the directory has no `.cactus-project` file. Give `--project` |
| a file is missing in the function | `cactus deploy --dry-run` lists what is left out, and why |
| a change does not show up | a function reads a file that Cactus did not see it use. Once, `cactus deploy --rebuild` |
| no certificate is trusted | the platform has a certificate of its own. Add its authority to those of your system |
| `runs` fails with a 503 | the platform has no [scheduler](https://docs.cactus.bluepelicansoft.com/build-functions/runs#the-scheduler), or it is down |
| `calls` or `stats` say that the platform keeps no history | an administrator can [turn it on](https://docs.cactus.bluepelicansoft.com/operate/observability) |

`cactus version` shows the versions of the command line, the SDK, Graft and the platform. Add them when you
[report a problem](https://github.com/cactus-platform/saguaro/issues), without your token.

For errors of functions and deploys, see [Troubleshooting of Cactus](https://docs.cactus.bluepelicansoft.com/operate/troubleshooting).
