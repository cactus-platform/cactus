/** An HTTP route of a function, below its name. */
export function http(method, path = "/") {
    return { kind: "http", method, path };
}
