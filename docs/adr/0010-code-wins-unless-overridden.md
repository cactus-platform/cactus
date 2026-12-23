---
status: accepted
---


# Code wins over cactus.yaml unless the file says override

The same setting can be written in code and in `cactus.yaml`. By default the file only fills in what
the code leaves out, as today. A block with `precedence: override` replaces what the code says, for
people who run a function they do not want to edit. Making the file always win would be simpler, but
reading a function would no longer tell how it runs. For the same reason, a deploy lists every value
that was overridden.
