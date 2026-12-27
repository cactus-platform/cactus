---
status: accepted
---

# Functions share no memory

A class looks like an object that lives between calls. On Cactus it is a way to group functions: each has
instances of its own, any number of them, that end when they are idle. What a method keeps in `self` is there
for a later call of the same instance at best, and never for another method.

We could have run the methods of a class in one instance. They would then share their limits, their network
and their secrets, and one slow method would hold up the others: the reasons to have functions at all. What
has to last goes to a database, and what a caller and a function both need goes into the call.
