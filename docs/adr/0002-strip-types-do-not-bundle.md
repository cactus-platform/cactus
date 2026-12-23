# Strip types, do not bundle

Node.js runs TypeScript by removing its types. We rely on that instead of bundling each function.
Bundling would support enums, decorators and path aliases, and start faster with many dependencies, but
adds a build tool and source maps between the user's code and what runs. The analyzer reports what
Node.js cannot run, so nobody finds out from a crash.
