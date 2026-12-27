// A trip that is booked in steps. When one booking fails, the others are canceled.
import { StepError, cactuize, cactus, cron, queue, step } from "cactuskit";

type Trip = { city: string; nights?: number };
type Booking = { what: string; city: string };

export const book = cactuize({ method: "POST", visibility: "project" }, ({ what, city }: Booking) => {
  if (what === "hotel" && city === "Atlantis") throw new Error("every hotel is under water");
  console.log(`booked the ${what} in ${city}`);
  return { id: `${what}-${city}` };
});

export const cancel = cactuize({ method: "POST", visibility: "project" }, ({ id }: { id: string }) => {
  console.log(`canceled ${id}`);
  return { canceled: id };
});

// Runs again from the top after each step, with the saved results. Both bookings run at the same time.
export const trip = cactuize({ workflow: true, method: "POST" }, async ({ city, nights = 2 }: Trip) => {
  const train = step.call<{ id: string }>("book", { what: "train", city }, { name: "train" });
  const hotel = step.call<{ id: string }>("book", { what: "hotel", city }, { name: "hotel", retries: 1 });
  const [byTrain, atHotel] = await Promise.allSettled([train, hotel]);
  if (byTrain.status === "fulfilled" && atHotel.status === "fulfilled") {
    return { train: byTrain.value.id, hotel: atHotel.value.id, nights };
  }
  for (const done of [byTrain, atHotel]) {
    if (done.status === "fulfilled") await step.call("cancel", { id: done.value.id });
    else if (!(done.reason instanceof StepError)) throw done.reason;
  }
  return { canceled: city };
});

// A queue in front of the same bookings, filled by a request and by a schedule.
export const wish = cactuize({ method: "POST", network: "cactus" }, async ({ city }: Trip) => ({
  run: await cactus.enqueue("wishes", { city }, { delay: 5 }),
}));

export const plan = cactuize({ triggers: [queue("wishes")], retries: 2 }, ({ city }: Trip, { run }) => {
  console.log(`attempt ${run?.attempt}: looking for trips to ${city}`);
  return { city, found: city.length };
});

export const weekly = cactuize({ triggers: [cron("0 9 * * 1", "Europe/Paris")], network: "cactus" }, () =>
  cactus.enqueue("wishes", { city: "Lisbon" }));
