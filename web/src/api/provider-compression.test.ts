import assert from "node:assert/strict";
import test from "node:test";
import {
  applyProviderEdit,
  normalizeRequestCompression,
  providerEditorRows,
  type ProviderGroup,
} from "./provider-compression.ts";

const groups: ProviderGroup[] = [
  { name: "empty", keys: [] },
  {
    name: "codex-main",
    "base-url": "https://example.test",
    "request-compression": false,
    "connection-pool": { enabled: true, size: 2 },
    keys: [
      { "api-key": "one", name: null, "request-compression": null },
      { "api-key": "two", name: "alternate", "request-compression": "gzip", "connection-pool": { enabled: null, size: 3 } },
    ],
  },
  { name: "codex-3", keys: [{ "api-key": "three" }] },
];

test("OAuth distinguishes explicit off from an absent compression override", () => {
  for (const raw of [false, "False", "none", " off ", "DISABLED", "identity"]) {
    assert.equal(normalizeRequestCompression(raw), "none");
  }
  assert.equal(normalizeRequestCompression(" AUTO "), "auto");
  assert.equal(normalizeRequestCompression(undefined), undefined);
  assert.equal(normalizeRequestCompression(null), undefined);
});

test("editing a different field preserves group defaults and key overrides including null", () => {
  const [one, two, three] = providerEditorRows("codex", groups);
  assert.equal(one!.entry.name, "codex-main");
  assert.equal(one!.inheritedCompression, "none");
  assert.equal(one!.entry["request-compression"], undefined);
  assert.equal(two!.entry.name, "alternate");
  assert.equal(two!.entry["request-compression"], "gzip");
  assert.deepEqual(two!.entry["connection-pool"], { enabled: true, size: 3 });
  assert.equal(three!.entry.name, undefined);
  const expected = structuredClone(groups);
  expected[1]!.keys[0]!.disabled = true;
  const saved = applyProviderEdit("codex", groups, 0, { ...one!.entry, disabled: true });
  assert.deepEqual(saved, expected);
  assert.equal(groups[1]!.keys[0]!.disabled, undefined);
});

test("an explicit auto or none overrides a group and clearing it restores inheritance", () => {
  const raw = [{ name: "named", "request-compression": "gzip", keys: [{ "api-key": "one" }, { "api-key": "two", "request-compression": true }] }];
  const [first, second] = providerEditorRows("claude", raw);
  assert.equal(second!.entry["request-compression"], "auto");
  for (const mode of ["none", "auto"]) {
    const saved = applyProviderEdit("claude", raw, 0, { ...first!.entry, "request-compression": mode });
    assert.equal(saved[0]!["request-compression"], "gzip");
    assert.equal(saved[0]!.keys[0]!["request-compression"], mode);
    assert.equal(saved[0]!.keys[1]!["request-compression"], true);
    assert.deepEqual(applyProviderEdit("claude", saved, 0, first!.entry), raw);
  }
});

test("changing a group-only URL isolates the edited key while preserving names and compression", () => {
  const rows = providerEditorRows("codex", groups);
  const edited = { ...rows[1]!.entry, "base-url": "https://new.test" };
  const saved = applyProviderEdit("codex", groups, 1, edited);
  const reloaded = providerEditorRows("codex", saved);
  assert.deepEqual(reloaded, [rows[0], { ...rows[1], entry: edited }, rows[2]]);
});

test("add and delete address flattened rows without rebuilding siblings or persisting auth indexes", () => {
  const entry = { name: "custom", "base-url": "https://new.test", "api-key": "new", "request-compression": "none", "auth-index": "temp" };
  const added = applyProviderEdit("codex", groups, -1, entry);
  assert.equal(added[3]!["base-url"], entry["base-url"]);
  assert.equal(added[3]!.keys[0]!["base-url"], undefined);
  assert.equal(added[3]!.keys[0]!["auth-index"], undefined);
  assert.deepEqual(applyProviderEdit("codex", added, 3, null), groups);
  const removed = applyProviderEdit("codex", groups, 0, null);
  assert.deepEqual(removed[1], { ...groups[1], keys: [groups[1]!.keys[1]] });
  assert.deepEqual(applyProviderEdit("codex", removed, 0, null), [groups[0], groups[2]]);
});

test("a stale index cannot re-create a provider removed by another editor", () => {
  for (const kind of ["openai-compatibility", "codex"]) {
    assert.throws(() => applyProviderEdit(kind, [], 0, { name: "removed" }), RangeError);
    assert.throws(() => applyProviderEdit(kind, [], 0, null), RangeError);
  }
});

test("OpenAI compatible groups normalize YAML booleans and retain their own list of keys", () => {
  const kind = "openai-compatibility";
  const raw = [{ name: "compat", "request-compression": false, keys: [{ "api-key": "one", auth_index: "temp" }] }];
  const [row] = providerEditorRows(kind, raw);
  assert.equal(row!.entry["request-compression"], "none");
  const toggled = applyProviderEdit(kind, raw, 0, { ...row!.entry, disabled: true });
  assert.equal(toggled[0]!["request-compression"], false);
  const saved = applyProviderEdit(kind, raw, 0, { ...row!.entry, "request-compression": "zstd" });
  assert.deepEqual(saved, [{ name: "compat", "request-compression": "zstd", keys: [{ "api-key": "one" }] }]);
  assert.deepEqual(applyProviderEdit(kind, saved, 0, null), []);
});

test("Files purpose override follows the edited Codex key or compatibility group", () => {
  const field = "force-file-purpose-user-data";
  const keys = [{ "api-key": "first" }, { "api-key": "second" }];
  const raw = [{ name: "sample", keys }];
  for (const kind of ["codex", "openai-compatibility"]) {
    const [row] = providerEditorRows(kind, raw);
    const saved = applyProviderEdit(kind, raw, 0, { ...row!.entry, [field]: true });
    const [updated, sibling] = providerEditorRows(kind, saved);
    assert.equal(updated!.entry[field], true);
    if (kind === "codex") assert.equal(sibling!.entry[field], undefined);
    else assert.deepEqual(saved[0]!.keys, keys);
    const cleared = applyProviderEdit(kind, saved, 0, { ...updated!.entry, [field]: false });
    assert.equal(providerEditorRows(kind, cleared)[0]!.entry[field], false);
  }
});
