/** Under this symbol the platform finds what a function declares. */
const declaration = Symbol.for("cactus.declaration");
export function cactuize(options, handler) {
    if (typeof options !== "object" || options === null || typeof handler !== "function") {
        throw new TypeError("cactuize takes its options and a function: cactuize({}, () => ...)");
    }
    if (options.stateful && !options.websocket)
        throw new TypeError("stateful is for WebSockets: add websocket: true");
    if (options.websocket) {
        if (options.raw || options.method || options.entries)
            throw new TypeError("a WebSocket function has a path, and no method, entries or raw");
        if (options.middlewares?.length)
            throw new TypeError("middlewares run around requests; a WebSocket function has none");
    }
    const features = { middlewares: options.middlewares?.length, auth: options.auth, websocket: options.websocket };
    for (const [feature, used] of Object.entries(features)) {
        if (used)
            requireShim(feature);
    }
    // A new function each time, so one handler can be declared twice.
    const declared = (...args) => handler(...args);
    Object.defineProperty(declared, declaration, { value: Object.freeze({ ...options, handler }) });
    return declared;
}
/** Refuses to load on a platform that would silently skip a check. */
function requireShim(feature) {
    const env = process.env;
    if (env.CACTUS_TARGET !== undefined && !(env.CACTUS_SHIM_FEATURES ?? "").split(",").includes(feature)) {
        throw new Error(`this Cactus platform does not run ${feature}; upgrade it`);
    }
}
