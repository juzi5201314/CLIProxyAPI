import assert from "node:assert/strict";
import test from "node:test";
import { providerNames } from "../../api/provider-compression.ts";
import {
  createEmptyParamRow,
  createEmptyRawParamRow,
  editPayloadRules,
  parsePayloadParamsRules,
  parsePayloadRawRules,
  serializePayloadParamsRules,
  serializePayloadRawRules,
  validatePayloadParamsRulesDrafts,
} from "./payload-rules-model.ts";

const models = [{ name: "*", provider: 123 }];

test("editing a sibling keeps scalar provider restrictions, multiline text and raw wire types", () => {
  const params = { instructions: "first\nsecond\n", empty: "", nullable: null, nested: { enabled: false } };
  const normal = parsePayloadParamsRules([{ models, params }]);
  normal[0]!.params[0]!.text += "third";
  assert.deepEqual(serializePayloadParamsRules(normal), [{
    models: [{ name: "*", provider: "123" }], params: { ...params, instructions: "first\nsecond\nthird" },
  }]);

  const rawParams = { skip: null, writeNull: "null", count: 1, enabled: false, obj: { a: 1 }, list: [2] };
  const raw = parsePayloadRawRules([{ models: [{ name: "*", provider: false }], params: rawParams }]);
  raw[0]!.params[2]!.raw = "42";
  assert.deepEqual(serializePayloadRawRules(raw), [{
    models: [{ name: "*", provider: "false" }], params: { ...rawParams, count: "42" },
  }]);
});

test("invalid typed edits survive switching sections without producing expert-mode wire data", () => {
  for (const [kind, text] of [["number", "oops"], ["json", "{"]] as const) {
    const rules = parsePayloadParamsRules([{ models, params: { a: 1 } }]);
    rules[0]!.params = [createEmptyParamRow("a", kind, text)];
    const edit = editPayloadRules(rules, validatePayloadParamsRulesDrafts, serializePayloadParamsRules);
    assert.equal(edit.wire, undefined);
    assert.equal(edit.issues[0]!.code, `param_${kind}_invalid`);
    assert.equal(edit.rules[0]!.params[0]!.kind, kind);
    assert.equal(edit.rules[0]!.params[0]!.text, text);
  }
});

test("trimmed parameter paths must be unique within each normal or raw rule", () => {
  const source = [{ models, params: { a: 1 } }, { models, params: { a: 2 } }];
  const normal = parsePayloadParamsRules(source);
  const raw = parsePayloadRawRules(source);
  assert.deepEqual(validatePayloadParamsRulesDrafts(normal), []);
  assert.deepEqual(validatePayloadParamsRulesDrafts(raw), []);
  normal[0]!.params.push(createEmptyParamRow(" a "));
  raw[0]!.params.push(createEmptyRawParamRow(" a ", "null"));
  const expected = [{ ruleIndex: 0, code: "param_path_duplicate", itemIndex: 1 }];
  assert.deepEqual(validatePayloadParamsRulesDrafts(normal), expected);
  assert.deepEqual(validatePayloadParamsRulesDrafts(raw), expected);
});

test("provider choices inherit real group names, not migration placeholders or overridden names", () => {
  assert.deepEqual(providerNames("codex", [
    { name: "codex-main", keys: [{}, { name: "other" }, { name: "" }] },
    { name: "codex-3", keys: [{}, { name: "codex-2" }] },
    { name: "codex-01", keys: [{ name: null }] },
    { name: "unused", keys: [{ name: 123 }] },
  ]), ["codex-main", "other", "codex-2", "codex-01", "123"]);
  assert.deepEqual(providerNames("openai-compatibility", [
    { name: "openai-compatibility-1", keys: [{ name: "ignored" }] },
  ]), ["openai-compatibility-1"]);
});
