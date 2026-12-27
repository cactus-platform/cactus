import { checkRetries, replay } from "./step.js";
/** Under this symbol the platform finds what a function declares. */
export const declaration = Symbol.for("cactus.declaration");
export function cactuize(options, handler) {
    if (typeof handler === "object" && handler !== null && typeof options === "object" && options !== null)
        return group(options, handler);
    if (typeof options !== "object" || options === null || typeof handler !== "function") {
        throw new TypeError("cactuize takes its options and a function: cactuize({}, () => ...)");
    }
    if (options.stateful && !options.websocket)
        throw new TypeError("stateful is for WebSockets: add websocket: true");
    if (options.triggers && options.entries)
        throw new TypeError("entries is the former name of triggers: use only triggers");
    if ("prefix" in options)
        throw new TypeError("prefix is for a group of functions; the path of a function is in its triggers");
    checkRetries(options.retries);
    const queued = options.triggers?.find((t) => t.kind !== "http")?.kind;
    if (queued && (options.raw || options.middlewares?.length)) {
        throw new TypeError(`a ${queued} trigger has no request, which raw and middlewares are about`);
    }
    if (options.workflow) {
        for (const option of ["auth", "middlewares", "cache", "raw", "websocket"]) {
            const value = options[option];
            if (Array.isArray(value) ? value.length : value)
                throw new TypeError(`${option} is about requests that wait for an answer, and nobody waits for a workflow`);
        }
    }
    if (options.websocket) {
        if (options.raw || options.method || options.triggers || options.entries)
            throw new TypeError("a WebSocket function has a path, and no method, triggers or raw");
        if (options.middlewares?.length)
            throw new TypeError("middlewares run around requests; a WebSocket function has none");
    }
    const features = { middlewares: options.middlewares?.length, auth: options.auth, websocket: options.websocket, runs: queued, workflow: options.workflow };
    for (const [feature, used] of Object.entries(features)) {
        if (used)
            requireShim(feature);
    }
    return declare({ ...options, handler, ...(options.workflow ? { replay } : {}) });
}
function declare(about) {
    // A new function each time, so one handler can be declared twice.
    const declared = (...args) => about.handler(...args);
    Object.defineProperty(declared, declaration, { value: Object.freeze(about) });
    return declared;
}
const SHARED = new Set([
    "prefix", "visibility", "scopes", "auth", "middlewares", "attributes", "network", "warm",
    "memory", "cpu", "timeout", "maxConcurrency", "retries", "onSuccess", "onError",
]);
/** The functions of a group, with the checks of the group around each. */
function group(options, functions) {
    for (const name of Object.keys(options)) {
        if (!SHARED.has(name))
            throw new TypeError(`${name} is about one function, not about a group of them`);
    }
    checkRetries(options.retries);
    if (options.auth)
        requireShim("auth");
    if (options.middlewares?.length)
        requireShim("middlewares");
    const out = {};
    for (const [name, fn] of Object.entries(functions)) {
        const own = fn?.[declaration];
        if (typeof own?.handler !== "function")
            throw new TypeError(`${name} is not declared: write ${name}: cactuize({ ... }, handler)`);
        const middlewares = [...(options.middlewares ?? []), ...(own.middlewares ?? [])];
        out[name] = declare({ ...own, ...((own.auth ?? options.auth) ? { auth: own.auth ?? options.auth } : {}), ...(middlewares.length ? { middlewares } : {}) });
    }
    Object.defineProperty(out, declaration, { value: Object.freeze({ ...options, functions: Object.keys(functions) }) });
    return Object.freeze(out);
}
/** Refuses to load on a platform that would silently skip a check. */
function requireShim(feature) {
    const env = process.env;
    if (env.CACTUS_TARGET !== undefined && !(env.CACTUS_SHIM_FEATURES ?? "").split(",").includes(feature)) {
        throw new Error(`this Cactus platform does not run ${feature}; upgrade it`);
    }
}
