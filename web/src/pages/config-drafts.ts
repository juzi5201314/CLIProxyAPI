import type { PayloadEdits } from "../components/config/payload-rules-model.ts";

type Doc = Record<string, unknown>;
export type ConfigDrafts = Record<string, { original: string; value: Doc; edits?: PayloadEdits; dirty?: boolean }>;

export function isDoc(value: unknown): value is Doc {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** PATCH merges mappings; removing an existing key requires replacing its section. */
function hasRemovedObjectKey(original: unknown, draft: unknown): boolean {
  if (!isDoc(original) || !isDoc(draft)) return false;
  for (const [key, value] of Object.entries(original)) {
    if (!(key in draft) || (isDoc(value) && hasRemovedObjectKey(value, draft[key]))) return true;
  }
  return false;
}

/** The two virtual sections must never see each other's unsaved edits. */
export function configSection(config: Doc, name: string): Doc {
  if (name === "payload" || name === "requests") {
    const { payload, ...network } = isDoc(config.requests) ? config.requests : {};
    if (name === "requests") return network;
    return isDoc(payload) ? payload : {};
  }
  return (config[name] ?? {}) as Doc;
}

interface ConfigWrite {
  method: "delete" | "put" | "patch";
  path: string;
  body?: Doc;
  sections: string[];
}

export function planConfigWrites(config: Doc, drafts: ConfigDrafts, names: string[]): ConfigWrite[] {
  const writes: ConfigWrite[] = [];
  const both = names.includes("requests") && names.includes("payload");
  for (const name of names) {
    const { original, value } = drafts[name]!;
    // A background refetch (including a YAML save) can change this section's base.
    const persisted = configSection(config, name);
    if (JSON.stringify(persisted) !== original) throw new Error("precondition_failed");
    if (name === "payload") {
      if (!both) {
        const target = { path: "requests/payload", sections: [name] };
        writes.push(Object.keys(value).length ? { ...target, method: "put", body: value } : { ...target, method: "delete" });
      }
      continue;
    }
    const replace = hasRemovedObjectKey(persisted, value);
    if (name === "requests" && (both || replace)) {
      const body = { ...value };
      if (both) {
        const next = drafts.payload!.value;
        if (Object.keys(next).length) body.payload = next;
      } else if (isDoc(config.requests) && "payload" in config.requests) {
        body.payload = config.requests.payload;
      }
      writes.push({ method: "put", path: name, body, sections: both ? [name, "payload"] : [name] });
    } else {
      writes.push({ method: replace ? "put" : "patch", path: name, body: value, sections: [name] });
    }
  }
  return writes;
}

export async function saveConfigWrites(
  writes: ConfigWrite[],
  etag: string,
  send: (write: ConfigWrite, etag: string) => Promise<string>,
  saved: (names: string[]) => void,
): Promise<void> {
  for (const write of writes) {
    // A fresh GET here could pick up another writer's ETag and mask a conflict.
    if (!etag) throw new Error("precondition_failed");
    etag = await send(write, etag);
    saved(write.sections);
  }
}

export function clearSavedDrafts(current: ConfigDrafts, submitted: ConfigDrafts, names: string[]): ConfigDrafts {
  const next = { ...current };
  for (const name of names) {
    if (current[name] === submitted[name]) delete next[name];
  }
  return next;
}
