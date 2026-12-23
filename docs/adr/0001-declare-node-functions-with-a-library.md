# Declare Node.js functions with a library

Go functions are declared with a comment, which needs no dependency. For Node.js we chose a library
call, `export const hello = cactuize({ ... }, handler)`, as in Python: editors complete and check the
options and the types of the handler. The cost is a package to publish and to keep compatible, so the
platform adds a pinned copy to projects that do not install it.
