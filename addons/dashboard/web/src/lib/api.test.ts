import { describe, expect, it } from "vitest";
import { REQUEST_TIMEOUT_MS, SERVER_READ_TIMEOUT_MS } from "./api";

describe("request timeout", () => {
  it("outlasts tando-dash's read budget by a margin (one slow host must not abort the overview)", () => {
    expect(REQUEST_TIMEOUT_MS).toBeGreaterThanOrEqual(SERVER_READ_TIMEOUT_MS + 5000);
  });
  it("is above the CLI's 15 s per-host watchdog", () => {
    expect(REQUEST_TIMEOUT_MS).toBeGreaterThan(15000 + 5000);
  });
});
