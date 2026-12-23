/** Under this symbol the platform finds what a function declares. */
const declaration = Symbol.for("cactus.declaration");
export function cactuize(options, handler) {
    if (typeof options !== "object" || options === null || typeof handler !== "function") {
        throw new TypeError("cactuize takes its options and a function: cactuize({}, () => ...)");
    }
    for (const [feature, used] of [["middlewares", options.middlewares?.length], ["auth", options.auth]]) {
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
