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
/**
 * Runs the function for what another service sends to `POST path`, below the function's name, once
 * its signature is checked. `secret` is the name of the environment variable that has the secret,
 * not the secret itself. The function gets a `Webhook`.
 */
export function webhook(provider, secret, path = "/") {
    return { kind: "webhook", provider, secret, path };
}
/** Runs the function for what is put in a queue, see `cactus.enqueue`. Also a destination. */
export function queue(name) {
    return { kind: "queue", name };
}
