// One function for each kind of visibility. ASKER is replaced by the smoke test.
import { cactuize, cactus } from "cactuskit";

/** Counts characters. */
export const listed = cactuize(
  { method: "POST", visibility: ["ASKER/prod/*"], attributes: { "smoke.v1.tool": true } },
  ({ text }: { text: string }) => ({ count: text.length }),
);
export const near = cactuize({ visibility: "project" }, () => ({ near: true }));
export const closed = cactuize({ visibility: "public" }, () => ({ closed: true }));
export const report = cactuize({ network: "cactus" }, async () => ({ neighbour: await cactus.call("near") }));
