import type { LucideIcon } from "lucide-react";
import { cn } from "../lib/cn";
import { colors, navColors, type Color } from "../nav/tools";

const sizes = {
  sm: { box: "h-8 w-8 rounded-xl", icon: "h-4 w-4" },
  md: { box: "h-9 w-9 rounded-xl", icon: "h-5 w-5" },
  lg: { box: "h-12 w-12 rounded-2xl", icon: "h-6 w-6" },
};

/** A tool's icon: the icon in its colour on a light tint of it. On the navy sidebar (onNav), a light icon on a faint tint. */
export function ToolIcon({ icon: Icon, color, size = "md", onNav, className }: { icon: LucideIcon; color: Color; size?: keyof typeof sizes; onNav?: boolean; className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn("inline-flex shrink-0 items-center justify-center", onNav ? navColors[color] : `ring-1 ${colors[color]}`, sizes[size].box, className)}
    >
      <Icon className={sizes[size].icon} strokeWidth={1.9} />
    </span>
  );
}
