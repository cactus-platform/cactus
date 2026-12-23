import { cactuize, http } from "cactuskit";

import type { Order } from "./order.ts";

export const hello = cactuize({}, ({ name = "world" }: { name?: string }) => ({ hello: name }));

interface Creation {
  order: Record<string, unknown>;
}

export const create = cactuize({ method: "POST" }, async (input: Creation): Promise<Order> => ({ created: input.order }));

const item = cactuize({ entries: [http("GET", "/{id}")], memory: "512Mi", timeout: "10s" }, getItem);

function getItem({ id }: { id: string }) {
  return { id };
}

export { item };
