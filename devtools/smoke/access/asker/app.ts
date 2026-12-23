// Calls the functions of the other project. TOOLS is replaced by the smoke test.
import { cactuize, cactus, CactusError } from "cactuskit";

const attempt = async (work: () => Promise<unknown>) => {
  try {
    return { ok: await work() };
  } catch (error) {
    if (error instanceof CactusError) return { refused: error.status };
    throw error;
  }
};

export const ask = cactuize(
  { network: "cactus", scopes: ["cactus.v1.function.invoke@TOOLS", "cactus.v1.project.get@TOOLS"] },
  ({ name }: { name: string }) => attempt(() => cactus.call(`TOOLS/prod/${name}`, { text: "hello" })),
);
// The same without scopes: the other project agrees, this one does not.
export const unscoped = cactuize({ network: "cactus" }, () => attempt(() => cactus.call("TOOLS/prod/listed", { text: "hello" })));
export const read = cactuize(
  { network: "cactus", scopes: ["cactus.v1.project.get", "cactus.v1.project.get@TOOLS"] },
  ({ id }: { id: string }) => attempt(async () => (await cactus.request<any>("GET", `/api/v1/repositories/${id}`)).data.name),
);
export const isolated = cactuize({}, () => ({ api: process.env.CACTUS_API ?? null }));
