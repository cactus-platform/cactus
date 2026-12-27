/** An HTTP route of a function, below its name. */
export function http(method, path = "/") {
    return { kind: "http", method, path };
}
/**
 * Runs the function on a schedule such as `0 3 * * *` or `@daily`, in UTC unless a time
 * zone such as `Europe/Paris` is given.
 */
export function cron(schedule, timezone) {
    return { kind: "cron", schedule, ...(timezone ? { timezone } : {}) };
}
/** Runs the function for what is put in a queue, see `cactus.enqueue`. Also a destination. */
export function queue(name) {
    return { kind: "queue", name };
}
