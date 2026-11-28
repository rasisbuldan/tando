import { describe, expect, it } from "vitest";
import { demandRun, type DemandState } from "./resources";

describe("demandRun", () => {
  const empty: DemandState<unknown> = { loading: false, result: null, error: null, ranAtMs: null };
  it("drops the answer of the previous host after the page moved on", async () => {
    let st = empty;
    let shown = "vps";
    let answer!: (v: unknown) => void;
    const get = (() => new Promise((r) => { answer = r; })) as never;
    const done = demandRun("doctor", "vps", () => shown, (f) => { st = typeof f === "function" ? f(st) : f; }, get);
    shown = "vps2"; st = empty; // the page switched and the hook reset
    answer({ host: "vps", data: { checks: [] } });
    await done;
    expect(st).toEqual(empty);
  });
  it("keeps the answer for the host still on screen", async () => {
    let st = empty;
    const get = (async () => ({ host: "vps", data: { checks: [] } })) as never;
    await demandRun("doctor", "vps", () => "vps", (f) => { st = typeof f === "function" ? f(st) : f; }, get);
    expect(st.result).toMatchObject({ host: "vps" });
    expect(st.loading).toBe(false);
  });
});
