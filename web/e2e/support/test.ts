import { test as base, type APIRequestContext, type APIResponse } from "@playwright/test";

const METHODS = ["get", "post", "put", "patch", "delete", "head", "fetch"] as const;

/**
 * Playwright's test, whose `request` asks again when the edge refused it.
 * Nginx limits requests per address, and every browser of a run has the same
 * one. What Nginx refuses (Retry-After: 1) never reached the API, so it is
 * safe to send again; the API's own limits last longer and are not retried.
 */
export const test = base.extend({
  request: async ({ request }, use) => {
    const patient = new Proxy(request, {
      get(target, name) {
        const value: unknown = Reflect.get(target, name, target);
        if (typeof value !== "function") return value;
        const call = value.bind(target) as (...args: unknown[]) => Promise<APIResponse>;
        if (!METHODS.some((m) => m === name)) return call;
        return async (...args: unknown[]) => {
          for (let tries = 1; ; tries++) {
            const r = await call(...args);
            if (r.status() !== 429 || r.headers()["retry-after"] !== "1" || tries === 5) return r;
            await new Promise((done) => setTimeout(done, 1000 * tries));
          }
        };
      },
    }) satisfies APIRequestContext;
    await use(patient);
  },
});
