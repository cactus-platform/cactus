import { cactuize, http, parallel } from "cactuskit";

import { findUser, hasKey, quota, timed } from "./checks.ts";

export const hello = cactuize({}, ({ name = "world" }: { name?: string }) => ({ hello: name }));

export const order = cactuize(
  { entries: [http("GET", "/{id}"), http("DELETE", "/{id}")], memory: "128Mi", timeout: "5s" },
  ({ id }: { id: string }) =>
    id === "0" ? Response.json({ error: "no such order" }, { status: 404 }) : { id },
);

export const me = cactuize(
  { auth: hasKey, middlewares: [timed, parallel(findUser, quota)] },
  (_input, { state }) => state,
);

export const web = cactuize({ raw: true }, async (request) => {
  const { pathname } = new URL(request.url);
  return new Response(`${request.method} ${pathname}\n`, { headers: { "x-demo": "node" } });
});
