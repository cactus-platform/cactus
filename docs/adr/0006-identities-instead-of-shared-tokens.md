---
status: proposed
---


# Give functions an identity instead of shared tokens

Each function has an identity per environment, as with AWS execution roles and Azure managed
identities. Cactus proves it with a short-lived token that says only who the function is; what it may
do is looked up on every request. Putting the permissions in the token would save that lookup, but a
removed right would keep working until the token expired, and so would the rights of a release that was
rolled back.

What a function asks for (its scopes) lives in the repository, so anyone who can push code can widen
it. A limit per project, which only an admin changes and which lives outside the repository, caps it.
A scope beyond the limit is a warning at deploy, not an error: a project installed by many people
declares the most it can use, and each of them allows less.
