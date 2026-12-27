---
status: accepted
---

# One decorator for functions and classes

A class was declared with `cactuize_controller`, which had fewer options than `cactuize`: no `visibility`,
`scopes` or `auth`. Whoever put admin functions in a class had to protect every method by hand, and a
method that forgot was public. `cactuize` now does both. On a class it takes the options that make sense
for several functions, and its methods inherit them. A value of the method wins, because the exception
is written next to the code it is about, and the deploy warns when it opens more than the class does.

Options about one function, such as `triggers`, are errors on a class, and `prefix` is one on a function.
Inheriting is done once, in `build/lookup`, for every language.

Methods without the decorator are not deployed: a helper must not become an address because of the class
it is in. The other way round, a decorated method that Cactus cannot deploy, because its class is not
decorated or is inside of another one, used to be skipped. It is now an error. Inside of a function it is
only a warning, since tests declare functions there. A method that a class merely inherits is deployed
with its parent only, and the deploy says so.

A library that has the check of a class refuses to start on a platform whose shim would not run it.
`cactuize_controller` and `entries` stay as deprecated names.
