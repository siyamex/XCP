import type { LucideIcon } from "lucide-react";
import { cn } from "../lib/cn";
import { colors, type Color } from "../nav/tools";

const sizes = {
  sm: { box: "h-7 w-7 rounded-lg", icon: "h-4 w-4" },
  md: { box: "h-9 w-9 rounded-lg", icon: "h-5 w-5" },
  lg: { box: "h-12 w-12 rounded-xl", icon: "h-6 w-6" },
};

/** A tool's icon: white line art on a colour gradient tile. */
export function ToolIcon({ icon: Icon, color, size = "md", className }: { icon: LucideIcon; color: Color; size?: keyof typeof sizes; className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex shrink-0 items-center justify-center bg-linear-to-br text-white shadow-sm ring-1 ring-black/5 dark:ring-white/10",
        colors[color], sizes[size].box, className,
      )}
    >
      <Icon className={sizes[size].icon} strokeWidth={2} />
    </span>
  );
}
