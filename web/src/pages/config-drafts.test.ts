import assert from "node:assert/strict";
import test from "node:test";
import { configSection, planConfigWrites, saveConfigWrites, clearSavedDrafts } from "./config-drafts.ts";

const payload = { override: [{ models: [{ name: "*" }], params: { limit: 1 } }] };
const config = { requests: { "proxy-url": "old", optional: null, payload } };
const drafts = {
  requests: { original: JSON.stringify(configSection(config, "requests")), value: { "proxy-url": "new", optional: null } },
  payload: { original: JSON.stringify(payload), value: { filter: [{ models: [{ name: "*" }], params: ["limit"] }] } },
};

test("single saves isolate network and payload, including the expert JSON view and removals", () => {
  assert.deepEqual(configSection(config, "requests"), { "proxy-url": "old", optional: null });
  assert.equal(configSection(config, "payload"), payload);
  const [network] = planConfigWrites(config, drafts, ["requests"]);
  assert.deepEqual(network, { method: "patch", path: "requests", body: drafts.requests.value, sections: ["requests"] });
  const [rules] = planConfigWrites(config, drafts, ["payload"]);
  assert.deepEqual(rules, { method: "put", path: "requests/payload", body: drafts.payload.value, sections: ["payload"] });
  assert.deepEqual(clearSavedDrafts(drafts, drafts, rules!.sections), { requests: drafts.requests });
  assert.deepEqual(clearSavedDrafts(drafts, drafts, network!.sections), { payload: drafts.payload });
  const removal = { requests: { ...drafts.requests, value: {} }, payload: { ...drafts.payload, value: {} } };
  assert.deepEqual(planConfigWrites(config, removal, ["requests"]), [
    { method: "put", path: "requests", body: { payload }, sections: ["requests"] },
  ]);
  assert.equal(planConfigWrites(config, removal, ["payload"])[0]!.method, "delete");
  assert.deepEqual(planConfigWrites(config, removal, ["payload", "requests"])[0]!.body, {});
  assert.deepEqual(clearSavedDrafts(removal, drafts, ["requests", "payload"]), removal);
});

test("refreshed config cannot authorize an older draft for the same section", () => {
  const refreshed = { requests: { ...config.requests, payload: { override: [] } } };
  assert.throws(() => planConfigWrites(refreshed, drafts, ["requests", "payload"]), /precondition_failed/);
  assert.equal(planConfigWrites(refreshed, drafts, ["requests"])[0]!.method, "patch");
});

test("save all merges sibling sections once and chains only the latest ETag", async () => {
  const all = { ...drafts, server: { original: "{}", value: { host: "example.test" } } };
  const writes = planConfigWrites(config, all, Object.keys(all));
  assert.equal(writes.length, 2);
  assert.deepEqual(writes[0]!.body, { ...drafts.requests.value, payload: drafts.payload.value });
  const sent: string[] = [];
  const saved: string[] = [];
  await saveConfigWrites(writes, "v1", async (write, etag) => {
    sent.push(`${write.path}:${etag}`);
    return `v${sent.length + 1}`;
  }, (names) => saved.push(...names));
  assert.deepEqual(sent, ["requests:v1", "server:v2"]);
  assert.deepEqual(saved, Object.keys(all));

  for (const initial of ["", "v1"]) {
    const completed: string[] = [];
    await assert.rejects(saveConfigWrites(writes, initial, async () => "", (names) => completed.push(...names)), /precondition_failed/);
    assert.deepEqual(completed, initial ? ["requests", "payload"] : []);
  }
});
