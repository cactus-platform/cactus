---
status: accepted
---

# A function changes with the files it uses

The hash of an image covered the whole project, so changing one line rebuilt every function and threw away
every warm instance. A function now has a signature: its files, its dependencies, its runtime, its shim
and its settings. The files are those that its imports lead to, found by the same analyzers that find the
functions, plus everything that is not source code, since any function may read that.

Following imports can miss something. Two rules make that safe. When the code loads modules in a way that
cannot be followed, the function gets the whole project, as before, and the deploy says why. And the image
contains exactly the files of the signature, so a file that was missed is an error when the function starts,
never old code that seems to work.

We did not ask people to list the files of each function, because nobody would keep the list right.
`source.include` is there for what no import shows. Finding the imports by running the code would be exact,
but a deploy never runs the code of a project outside of its container.

A signature does not notice a newer base image, or a newer version of a dependency without a fixed one.
`cactus deploy --rebuild` is for that.
