import type { LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";

export function KindPill({ active, onClick, icon: Icon, label, count }: {
  active: boolean;
  onClick: () => void;
  icon: LucideIcon;
  label: string;
  count: number;
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={cn(
        "inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg border px-3 text-xs transition-colors duration-150 cursor-pointer",
        active ? "border-foreground/15 bg-foreground text-background font-medium"
          : "border-border bg-card text-muted-foreground hover:bg-secondary/70 hover:text-foreground",
      )}
    >
      <Icon className="size-3.5" />
      <span>{label}</span>
      <span className={cn("rounded px-1.5 text-[10px] tabular-nums font-mono font-medium",
        active ? "bg-background/15 text-background" : "bg-muted text-muted-foreground")}>{count}</span>
    </button>
  );
}
