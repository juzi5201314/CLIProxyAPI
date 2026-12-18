import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ArrowRight, Plus, Settings2, Trash2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import type { CredentialModelEntry } from "@/api/types";
import { cn } from "@/lib/utils";

/** Normalize custom model entries to match backend SanitizeCredentialModels semantics. */
export function normalizeCredentialModels(raw?: CredentialModelEntry[]): CredentialModelEntry[] {
  if (!Array.isArray(raw)) return [];
  const out: CredentialModelEntry[] = [];
  const seen = new Set<string>();
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const name = String(item.name ?? "").trim();
    if (!name) continue;
    let alias = String(item.alias ?? "").trim();
    const displayName = String(item["display-name"] ?? "").trim();
    let fork = Boolean(item.fork);
    let forceMapping = Boolean(item["force-mapping"]);
    if (alias === name) {
      alias = "";
    }
    if (!alias) {
      fork = false;
      forceMapping = false;
    }
    const dedupKey = alias ? `a:${alias.toLowerCase()}` : `n:${name.toLowerCase()}`;
    if (seen.has(dedupKey)) continue;
    seen.add(dedupKey);

    const entry: CredentialModelEntry = { name };
    if (alias) entry.alias = alias;
    if (displayName) entry["display-name"] = displayName;
    if (fork) entry.fork = true;
    if (forceMapping) entry["force-mapping"] = true;
    if (typeof item.openapi === "boolean") entry.openapi = item.openapi;
    out.push(entry);
  }
  return out;
}

export function CredentialCustomModelsEditor({
  models,
  isVertex,
  onChange,
}: {
  models: CredentialModelEntry[];
  isVertex: boolean;
  onChange: (next: CredentialModelEntry[]) => void;
}) {
  const { t } = useTranslation();
  const [quickInput, setQuickInput] = useState("");

  const commitQuickInput = (allowEmptyRow: boolean) => {
    const parts = quickInput
      .split(/[\s,]+/)
      .map((part) => part.trim())
      .filter(Boolean);
    if (parts.length === 0) {
      if (allowEmptyRow) {
        onChange([...models, { name: "" }]);
      }
      return;
    }
    const existingNames = new Set(
      models
        .filter((item) => !item.alias || item.alias.trim() === item.name.trim())
        .map((item) => item.name.trim().toLowerCase()),
    );
    const additions: CredentialModelEntry[] = [];
    for (const part of parts) {
      const key = part.toLowerCase();
      if (existingNames.has(key)) continue;
      existingNames.add(key);
      additions.push({ name: part });
    }
    if (additions.length > 0) {
      onChange([...models, ...additions]);
    }
    setQuickInput("");
  };

  const updateRow = (index: number, patch: Partial<CredentialModelEntry>) => {
    onChange(models.map((entry, idx) => (idx === index ? { ...entry, ...patch } : entry)));
  };

  const removeRow = (index: number) => {
    onChange(models.filter((_, idx) => idx !== index));
  };

  return (
    <div className="space-y-2.5">
      <div className="flex items-center gap-2">
        <Input
          className="h-8 flex-1 font-mono text-xs"
          value={quickInput}
          placeholder={
            isVertex
              ? t("authFiles.customModelsPlaceholderVertex")
              : t("authFiles.customModelsPlaceholder")
          }
          onChange={(event) => setQuickInput(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Enter") {
              event.preventDefault();
              commitQuickInput(false);
            }
          }}
          onBlur={() => commitQuickInput(false)}
        />
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="h-8 shrink-0 gap-1 px-2.5 text-xs"
          onClick={() => commitQuickInput(true)}
        >
          <Plus className="size-3.5" />
          {t("authFiles.addCustomModel")}
        </Button>
      </div>

      {models.length === 0 ? (
        <p className="text-muted-foreground rounded-xl border border-dashed border-border/60 px-4 py-4 text-center text-xs">
          {t("authFiles.customModelsEmpty")}
        </p>
      ) : (
        <div className="space-y-1.5">
          {models.map((model, index) => {
            const name = String(model.name ?? "");
            const alias = String(model.alias ?? "");
            const hasDistinctAlias = alias.trim() !== "" && alias.trim() !== name.trim();
            const advancedSet = Boolean(
              model["display-name"] ||
                model.fork ||
                model["force-mapping"] ||
                (isVertex && model.openapi !== undefined),
            );
            return (
              <div
                key={index}
                className="flex items-center gap-2 rounded-xl border border-border/50 bg-secondary/30 px-2 py-2"
              >
                <Input
                  className="h-8 flex-1 font-mono text-xs"
                  value={name}
                  placeholder={isVertex ? "gemini-3.5-pro-preview" : "model-id"}
                  onChange={(event) => updateRow(index, { name: event.target.value })}
                />
                <ArrowRight className="text-muted-foreground size-3.5 shrink-0" />
                <Input
                  className="h-8 flex-1 font-mono text-xs"
                  value={alias}
                  placeholder={
                    name.trim()
                      ? t("providers.aliasPlaceholder", { name: name.trim() })
                      : t("authFiles.customModelAliasPlaceholder")
                  }
                  onChange={(event) => updateRow(index, { alias: event.target.value || undefined })}
                />
                <Popover>
                  <PopoverTrigger asChild>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      className={cn("size-7 shrink-0", advancedSet ? "text-primary" : "text-muted-foreground")}
                      title={t("providers.modelAdvanced")}
                    >
                      <Settings2 className="size-3.5" />
                    </Button>
                  </PopoverTrigger>
                  <PopoverContent align="end" className="w-76 space-y-3">
                    <div className="space-y-1.5">
                      <Label className="text-xs">{t("providers.displayName")}</Label>
                      <Input
                        className="h-8 text-xs"
                        value={model["display-name"] ?? ""}
                        onChange={(event) =>
                          updateRow(index, { "display-name": event.target.value || undefined })
                        }
                      />
                    </div>
                    <label
                      className={cn(
                        "flex items-center justify-between gap-3 text-xs",
                        hasDistinctAlias ? "cursor-pointer" : "cursor-not-allowed opacity-50",
                      )}
                    >
                      <span>{t("providers.fork")}</span>
                      <Switch
                        checked={Boolean(model.fork)}
                        disabled={!hasDistinctAlias}
                        onCheckedChange={(checked) => updateRow(index, { fork: checked || undefined })}
                      />
                    </label>
                    <label
                      className={cn(
                        "flex items-center justify-between gap-3 text-xs",
                        hasDistinctAlias ? "cursor-pointer" : "cursor-not-allowed opacity-50",
                      )}
                    >
                      <span>{t("providers.forceMapping")}</span>
                      <Switch
                        checked={Boolean(model["force-mapping"])}
                        disabled={!hasDistinctAlias}
                        onCheckedChange={(checked) =>
                          updateRow(index, { "force-mapping": checked || undefined })
                        }
                      />
                    </label>
                    {isVertex ? (
                      <div className="flex items-center justify-between gap-3 text-xs">
                        <span>{t("providers.modelOpenAPI")}</span>
                        <Select
                          value={
                            model.openapi === undefined ? "unset" : model.openapi ? "on" : "off"
                          }
                          onValueChange={(next) =>
                            updateRow(index, {
                              openapi: next === "unset" ? undefined : next === "on",
                            })
                          }
                        >
                          <SelectTrigger className="h-7 w-28 text-xs">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            <SelectItem value="unset">{t("providers.openapiFollowShort")}</SelectItem>
                            <SelectItem value="on">{t("providers.openapiOnShort")}</SelectItem>
                            <SelectItem value="off">{t("providers.openapiOffShort")}</SelectItem>
                          </SelectContent>
                        </Select>
                      </div>
                    ) : null}
                  </PopoverContent>
                </Popover>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  className="text-destructive size-7 shrink-0"
                  title={t("common.delete")}
                  onClick={() => removeRow(index)}
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
