import { declaration } from "./declare.js";
/**
 * A workflow: functions of the project by their names, one after the other, whose progress is
 * saved. Export the result: its name is the workflow's name.
 *
 *     export const order = chain(["validate", "charge", parallel("sendEmail", "updateStock")], {
 *       triggers: [queue("orders")],
 *     });
 *
 * Every function gets the result of the one before. After `parallel` the next one gets an
 * object with the result of each, by name. A request gets the id of the Run right away:
 * `{"run": "..."}`.
 */
export function chain(functions, options = {}) {
    if (!Array.isArray(functions) || functions.length === 0)
        throw new TypeError("a chain needs a list of at least one function");
    const steps = [];
    let before = [];
    let given;
    for (const member of functions) {
        const together = typeof member !== "string";
        const group = [];
        for (const call of together ? (member?.members ?? [undefined]) : [member]) {
            if (typeof call !== "string" || !call)
                throw new TypeError("a chain takes the names of functions, and parallel(...) groups of names");
            const base = call.replace(/[^A-Za-z0-9_]/g, "_");
            let name = base;
            for (let n = 2; steps.some((s) => s.name === name); n++)
                name = `${base}_${n}`;
            group.push(name);
            steps.push({ name, call, ...(before.length ? { after: before, input: given } : {}) });
        }
        before = group;
        given = together ? Object.fromEntries(group.map((g) => [g, `\${steps.${g}}`])) : `\${steps.${group[0]}}`;
    }
    const made = { steps, output: given };
    Object.defineProperty(made, declaration, { value: Object.freeze({ ...options, workflow: made }) });
    return Object.freeze(made);
}
