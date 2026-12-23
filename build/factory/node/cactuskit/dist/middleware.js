/** Groups checks that do not depend on each other, so they run at the same time. */
export function parallel(...members) {
    if (members.length === 0)
        throw new TypeError("parallel() needs at least one check");
    const names = new Set();
    for (const member of members) {
        if (typeof member !== "function")
            throw new TypeError("parallel() takes functions");
        if (!member.name)
            throw new TypeError("parallel() needs named functions: their name is the key in context.state");
        if (names.has(member.name))
            throw new TypeError(`parallel() has several checks named ${member.name}`);
        names.add(member.name);
    }
    return { members };
}
