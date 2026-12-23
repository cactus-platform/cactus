---
status: accepted
---


# Both projects agree to a call between them

A function may call a protected function of another project only if it has the scope to do so and the
target's `visibility` includes it. With the scope alone, any project could open another one to itself. With
the visibility alone, nobody could tell from a project what it reaches. The cost is one line on each side.
Within one project the target's setting is enough, since the same people own both ends.

A visibility accepts patterns such as `**/prod`. They never match pull request previews: a preview runs
unreviewed code, and a pattern meant for colleagues would let it call production.
