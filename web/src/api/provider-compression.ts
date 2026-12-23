type Entry = Record<string, unknown>;
export type ProviderGroup = Entry & { keys: Entry[] };
export type RequestCompression = "auto" | "zstd" | "gzip" | "none";
export interface ProviderEditorRow {
  entry: Entry;
  inheritedCompression?: RequestCompression;
}

const COMPAT = "openai-compatibility";
const COMPRESSION = "request-compression";

/** An absent override is distinct from both explicit auto and explicit none. */
export function normalizeRequestCompression(raw: unknown): RequestCompression | undefined {
  const value = String(raw ?? "").trim().toLowerCase();
  switch (value) {
    case "auto":
    case "gzip":
    case "zstd":
      return value;
    case "none":
    case "disabled":
    case "off":
    case "false":
    case "identity":
      return "none";
  }
}

// In expandV8Groups only null inherits. Other noncanonical API key values use auto.
function keyCompression(raw: unknown): RequestCompression | undefined {
  return raw == null ? undefined : normalizeRequestCompression(raw) ?? "auto";
}

function providerName(kind: string, group: ProviderGroup, key?: Entry): string {
  if (key?.name != null) return String(key.name).trim();
  const name = String(group.name ?? "").trim();
  const prefix = `${kind}-`;
  // Mirror isLegacyAutoV8GroupName: only unpadded positive indexes are placeholders.
  if (kind !== COMPAT && name.startsWith(prefix) && /^[1-9]\d*$/.test(name.slice(prefix.length))) return "";
  return name;
}

export function providerNames(kind: string, groups: unknown): string[] {
  if (!Array.isArray(groups)) return [];
  const names: string[] = [];
  for (const group of groups as ProviderGroup[]) {
    for (const key of kind === COMPAT ? [undefined] : group.keys) {
      const name = providerName(kind, group, key);
      if (name) names.push(name);
    }
  }
  return names;
}

function mergeOverrides(base: Entry, overrides: Entry): Entry {
  const result = { ...base };
  for (const [key, value] of Object.entries(overrides)) {
    if (value != null) result[key] = value;
  }
  return result;
}

function keyEditorEntry(kind: string, group: ProviderGroup, key: Entry): Entry {
  const { keys: _keys, ...shared } = group;
  const entry = mergeOverrides(shared, key);
  entry.name = providerName(kind, group, key) || undefined;
  // Keep the override separate so selecting auto can override a non-auto group.
  entry[COMPRESSION] = keyCompression(key[COMPRESSION]);
  if (group["connection-pool"] && key["connection-pool"]) {
    entry["connection-pool"] = mergeOverrides(group["connection-pool"] as Entry, key["connection-pool"] as Entry);
  }
  return entry;
}

export function providerEditorRows(kind: string, groups: ProviderGroup[]): ProviderEditorRow[] {
  const rows: ProviderEditorRow[] = [];
  for (const group of groups) {
    const inheritedCompression = keyCompression(group[COMPRESSION]);
    if (kind === COMPAT) {
      const { keys, ...rest } = group;
      rows.push({ entry: { ...rest, name: providerName(kind, group), [COMPRESSION]: inheritedCompression, "api-key-entries": keys } });
      continue;
    }
    for (const key of group.keys) {
      rows.push({ entry: keyEditorEntry(kind, group, key), inheritedCompression });
    }
  }
  return rows;
}

function stripAuthIndex({ "auth-index": _index, auth_index: _legacy, ...entry }: Entry): Entry {
  return entry;
}

/** Patch only changed fields, leaving inherited values and untouched key overrides on their original levels. */
function editKey(kind: string, group: ProviderGroup, index: number, next: Entry): ProviderGroup[] {
  const { keys, ...defaults } = group;
  const key = keys[index]!;
  const before = keyEditorEntry(kind, group, key);
  let split = false;
  for (const field of Object.keys({ ...before, ...next })) {
    const value = next[field];
    if (value === before[field] || JSON.stringify(value) === JSON.stringify(before[field])) continue;
    if (field === "base-url") {
      defaults[field] = value;
      split = true;
    } else if (field === "name") {
      // An explicitly empty name masks the group name; null would inherit it again.
      key.name = value ?? "";
    } else {
      // A key cannot clear an inherited field with null, nor replace a partial pool.
      if (field !== COMPRESSION && defaults[field] != null && (value == null || field === "connection-pool")) {
        delete defaults[field];
        split = true;
      }
      if (value == null) delete key[field];
      else key[field] = value;
    }
  }
  if (!split) return [group];
  const result: ProviderGroup[] = [];
  if (index > 0) result.push({ ...group, keys: keys.slice(0, index) });
  result.push({ ...defaults, keys: [key] });
  if (index + 1 < keys.length) result.push({ ...group, keys: keys.slice(index + 1) });
  return result;
}

/** The editor indexes individual keys, except for compatible providers where one row is one group. */
export function applyProviderEdit(kind: string, groups: ProviderGroup[], index: number, entry: Entry | null): ProviderGroup[] {
  const result: ProviderGroup[] = groups.map((group) => ({ ...stripAuthIndex(group), keys: group.keys.map(stripAuthIndex) }));
  const next = entry && stripAuthIndex(entry);
  if (kind === COMPAT) {
    if (index >= result.length) throw new RangeError("Provider no longer exists");
    if (next === null) result.splice(index, 1);
    else {
      const { "api-key-entries": keys, ...rest } = next;
      const original = result[index];
      if (original && rest.name === providerName(kind, original)) rest.name = original.name;
      if (original && rest[COMPRESSION] === keyCompression(original[COMPRESSION])) rest[COMPRESSION] = original[COMPRESSION];
      const updated = { ...rest, keys: Array.isArray(keys) ? keys.map(stripAuthIndex) : [] };
      if (index < 0) result.push(updated);
      else result[index] = updated;
    }
    return result;
  }
  if (index < 0 && next) {
    const { "base-url": baseURL, ...key } = next;
    result.push({ "base-url": baseURL, keys: [key] });
    return result;
  }
  for (const [i, group] of result.entries()) {
    if (index >= group.keys.length) {
      index -= group.keys.length;
      continue;
    }
    if (next === null) {
      group.keys.splice(index, 1);
      if (group.keys.length === 0) result.splice(i, 1);
    } else {
      result.splice(i, 1, ...editKey(kind, group, index, next));
    }
    return result;
  }
  throw new RangeError("Provider key no longer exists");
}
