import { cn, trafficFormat } from "@/lib/utils";
import { trafficIO, type TrafficUnit } from "@/lib/traffic-billing";

/** Compatibility alias. Direction counters belong to the current subject. */
export const nicIO = trafficIO;

export function TrafficIO({
  inbound = 0,
  outbound = 0,
  className,
  compact,
  unit,
}: {
  inbound?: number;
  outbound?: number;
  className?: string;
  compact?: boolean;
  unit?: TrafficUnit;
}) {
  const format = trafficFormat(unit);
  const io = trafficIO(inbound, outbound);
  if (compact) {
    return (
      <p className={cn("text-xs tabular-nums text-muted-foreground", className)}>
        入站 {format(io.inbound, unit ? 2 : 1)}
        <span className="mx-1.5 opacity-40">·</span>
        出站 {format(io.outbound, unit ? 2 : 1)}
        <span className="mx-1.5 opacity-40">·</span>
        <span className="font-medium text-foreground">汇总 {format(io.total, unit ? 2 : 1)}</span>
      </p>
    );
  }
  return (
    <div className={cn("grid grid-cols-3 gap-2 text-sm", className)}>
      <div className="rounded-md bg-muted/50 p-2">
        <p className="text-xs text-muted-foreground">入站</p>
        <p className="font-semibold tabular-nums">{format(io.inbound, unit ? 2 : 1)}</p>
      </div>
      <div className="rounded-md bg-muted/50 p-2">
        <p className="text-xs text-muted-foreground">出站</p>
        <p className="font-semibold tabular-nums">{format(io.outbound, unit ? 2 : 1)}</p>
      </div>
      <div className="rounded-md bg-primary/5 p-2">
        <p className="text-xs text-muted-foreground">汇总 · 入+出</p>
        <p className="font-semibold tabular-nums">{format(io.total, unit ? 2 : 1)}</p>
      </div>
    </div>
  );
}
