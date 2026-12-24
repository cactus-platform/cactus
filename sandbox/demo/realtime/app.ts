import { setTimeout as wait } from "node:timers/promises";

import { cactuize, cactus, events, ServerEvent } from "cactuskit";

/** The time, kept for ten seconds: look at the header X-Cactus-Cache. */
export const now = cactuize({ cache: "10s" }, () => ({ now: new Date().toISOString() }));

/** Counts down, one event per second. */
export const countdown = cactuize({ timeout: "2m" }, ({ from = "5" }: { from?: string }) =>
  events(
    (async function* () {
      for (let n = Math.min(Number(from) || 0, 60); n > 0; n--) {
        yield new ServerEvent({ left: n }, { id: String(n) });
        await wait(1000);
      }
      yield new ServerEvent("liftoff", { event: "done" });
    })(),
  ),
);

/** A chat. No instance runs while nobody writes. */
export const chat = cactuize<{ name?: string }>(
  { websocket: true, network: "cactus" },
  async ({ type, connection, message, session, query }) => {
    if (type === "connect") {
      session.name = query.name || "someone";
      return `welcome, ${session.name}`;
    }
    if (type !== "message") return undefined;
    const line = `${session.name}: ${message}`;
    const others = (await cactus.connections("chat")).filter((c) => c.id !== connection);
    await Promise.allSettled(others.map((c) => cactus.send(c.id, line)));
    return line;
  },
);

/** Guess a number. The game lives in variables, so the connection has an instance. */
export const guess = cactuize({ websocket: true, stateful: true, timeout: "10m" }, async (socket) => {
  const secret = 1 + Math.floor(Math.random() * 100);
  socket.send("guess a number from 1 to 100");
  let tries = 0;
  for await (const message of socket) {
    tries++;
    const n = Number(message);
    if (n === secret) {
      socket.send(`yes, after ${tries}`);
      return;
    }
    socket.send(n < secret ? "higher" : "lower");
  }
});
