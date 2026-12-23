---
status: accepted
---


# Functions act for a user with a pass, never with the user's token

A function that serves people, such as an assistant's gateway, must not do more than the person asking.
Cactus checks the user's token, removes it from the request, and hands the function a short-lived pass
tied to that function and that user. An action then needs the right of both. Forwarding the token would
be simpler, but every function a user calls could then act as them everywhere.

One pass names both the function and the user. It is created for each call and sent inside it, because
the environment of a running instance cannot be changed. It ends with the call's time limit. A function
that deliberately gives its pass away gives its access until then; nothing short of tying passes to
connections would prevent that. Actions that change something always need a user.
