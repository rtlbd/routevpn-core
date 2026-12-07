export function Logo({ className = "" }: { className?: string }) {
  return (
    <span className={`inline-flex items-center gap-2 font-semibold tracking-tight ${className}`}>
      <svg viewBox="0 0 32 32" className="size-6" aria-hidden>
        <rect width="32" height="32" rx="6" className="fill-ink" />
        <path d="M8 23V9h7.5a4.5 4.5 0 0 1 0 9H8m7 0 6 5" fill="none" className="stroke-signal" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
      RouteVPN
    </span>
  );
}
