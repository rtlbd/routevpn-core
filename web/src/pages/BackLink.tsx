import { Link } from "@tanstack/react-router";
import { ChevronLeft } from "lucide-react";

export function BackLink({ to, label }: { to: string; label: string }) {
  return (
    <Link to={to} className="mb-2 inline-flex items-center gap-0.5 text-sm text-muted hover:text-ink">
      <ChevronLeft size={16} />
      {label}
    </Link>
  );
}
