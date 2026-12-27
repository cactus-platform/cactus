import { cactuize, cron, http, queue, webhook } from "cactuskit";

import type { Order } from "./order.ts";

export const hello = cactuize({}, ({ name = "world" }: { name?: string }) => ({ hello: name }));

interface Creation {
  order: Record<string, unknown>;
}

export const create = cactuize({ method: "POST" }, async (input: Creation): Promise<Order> => ({ created: input.order }));

/**
 * Counts characters, words and lines.
 *
 * A second paragraph.
 *
 * @see hello
 */
export const described = cactuize(
  {
    visibility: ["project", "tools/prod/mcp"],
    scopes: ["cactus.v1.project.get", "cactus.role.viewer@shop"],
    network: "cactus",
    warm: 0,
    attributes: { example: { v1: { tool: true, order: 2, "args.text": "The text to measure" } }, "owner.team": "core" },
  },
  ({ text }: { text: string }) => text.length,
);

const item = cactuize(
  { triggers: [http("GET", "/{id}")], memory: "512Mi", timeout: "10s", cache: "5m", vary: ["accept-language", "x-tier"] },
  getItem,
);

function getItem({ id }: { id: string }) {
  return { id };
}

export { item };

export const chat = cactuize({ websocket: true, path: "/{room}" }, ({ message }) => message);
export const talk = cactuize({ websocket: true, stateful: true }, async (socket) => {
  for await (const message of socket) socket.send(message);
});

export const Admin = cactuize(
  {
    prefix: "manage", visibility: "private", network: "cactus", warm: 1, memory: "256Mi",
    retries: 2, onError: queue("alerts"), attributes: { "owner.team": "core" },
  },
  {
    /** Removes someone. */
    remove: cactuize({ method: "DELETE", path: "/{id}", attributes: { kind: "admin" } }, ({ id }: { id: string }) => id),
    clean: cactuize(
      { triggers: [cron("0 3 * * *", "Europe/Paris"), cron("@daily"), queue("clean"), webhook("github", "CLEAN_SECRET")], warm: 0, memory: "64Mi", retries: 0, onSuccess: ["create"], onError: [] },
      () => undefined,
    ),
  },
);

export const buy = cactuize({ workflow: true }, async ({ id }: { id: string }) => id);
