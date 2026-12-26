// A checkout that asks two other functions, to see where the time of a call goes.
import { cactuize, cactus } from "cactuskit";

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
// A line that is JSON and has a level can be found by it: cactus logs --level warning
const log = (level: string, message: string) => console.log(JSON.stringify({ level, message }));

export const price = cactuize({ visibility: "project" }, async ({ item = "" }: { item?: string }) => {
  await wait(20);
  return { cents: item.length * 100 };
});

export const stock = cactuize({ visibility: "project" }, async ({ item = "" }: { item?: string }) => {
  await wait(80); // the slow one
  if (item === "cactus") log("warning", "only 2 left");
  return { left: item === "cactus" ? 2 : 40 };
});

export const checkout = cactuize({ network: "cactus" }, async ({ item = "cactus" }: { item?: string }) => {
  if (item === "nothing") throw new Error("the cart is empty");
  const [{ cents }, { left }] = await Promise.all([
    cactus.call<{ cents: number }>("price", { item }),
    cactus.call<{ left: number }>("stock", { item }),
  ]);
  log("info", `sold a ${item}`);
  return { item, cents, left };
});
