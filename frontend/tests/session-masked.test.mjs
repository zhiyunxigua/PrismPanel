import assert from "node:assert/strict";
import test from "node:test";

const listeners = new Map();
globalThis.window = {
  __PRISM_RUNTIME__: { mode: "web" },
  location: { href: "https://panel.example.test/" },
  addEventListener(type, listener) { listeners.set(type, listener); },
  dispatchEvent(event) { listeners.get(event.type)?.(event); },
};

const { ensureSession, sessionState, resetSession } = await import("../src/session.js");
const { request } = await import("../src/api.js");
const missing = () => new Response("404 page not found\n", { status: 404 });
const success = (data) => Response.json({ success: true, data });

test("anonymous session 404 opens the login page", async () => {
  resetSession();
  globalThis.fetch = async (url) => url.endsWith("/auth/status") ? success({ initialized: true }) : missing();
  await ensureSession();
  assert.equal(sessionState.ready, true);
  assert.equal(sessionState.user, null);
});

test("a missing resource does not log out a valid user", async () => {
  sessionState.user = { username: "observer" };
  globalThis.fetch = async (url) => url.endsWith("/auth/session") ? success({ user: sessionState.user }) : missing();
  await assert.rejects(request("/api/v1/missing"), { code: "NOT_FOUND" });
  assert.equal(sessionState.user.username, "observer");
  globalThis.fetch = async () => Response.json({ success: false, error: { code: "SERVER_NOT_FOUND" } }, { status: 404 });
  await assert.rejects(request("/api/v1/servers/missing"), { code: "SERVER_NOT_FOUND" });
  assert.equal(sessionState.user.username, "observer");
});

test("a masked session expiry clears the user after checking the session", async () => {
  sessionState.user = { username: "observer" };
  globalThis.fetch = async () => missing();
  await assert.rejects(request("/api/v1/dashboard"), { code: "UNAUTHENTICATED", status: 404 });
  assert.equal(sessionState.user, null);
});
