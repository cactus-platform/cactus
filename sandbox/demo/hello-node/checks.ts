import type { AuthCheck, Check, Middleware } from "cactuskit";

export const hasKey: AuthCheck = (request) => request.headers.get("x-api-key") === "demo";

export const timed: Middleware = async (request, next) => {
  const start = performance.now();
  const response = await next(request);
  console.log(`took ${(performance.now() - start).toFixed(1)} ms`);
  return response;
};

export const findUser: Check = (request) => {
  const name = request.headers.get("x-user");
  return name ? { name } : Response.json({ error: "who are you?" }, { status: 401 });
};

export const quota: Check = () => 10;
