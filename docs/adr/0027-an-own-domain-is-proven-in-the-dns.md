---
status: accepted
---

# A domain belongs to who can change its DNS

Whoever may change a project can say that `api.example.com` is its domain. If the first one to say so got it, anybody could
take the traffic of a domain that already points at Cactus, or block it for its owner. So a project gets a token,
puts it in a TXT record, and only then the domain leads to it. Several projects may claim a domain, and one proves it.

We could have let only admins add domains. That is still possible (`--trust`), for networks without a public DNS, but it
makes an admin check by hand what the DNS can say. We could have read domains from `cactus.yaml`: a copy of
a project would then claim the domains of the original, so the fields there only warn.

A name below the wildcard domain needs no proof, because Cactus gives it. It is one label, `<project>--<environment>`, so
that one certificate covers all of them. Only names in small letters have one: `Shop` and `shop` are two projects, and the
second must not get the address of the first.

On such a host nothing but functions answers. That is why they may set cookies and show pages there, and not below `/run`,
where they share an origin with the API.
