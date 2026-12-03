/** The brand mark: "BR" on deep green with a gold dot (the only place gold appears by default). */
export function Logo({ withName = true }: { withName?: boolean }) {
  return (
    <span className="inline-flex items-center gap-2.5">
      <svg viewBox="0 0 32 32" className="size-8 shrink-0" aria-hidden="true">
        <rect width="32" height="32" rx="8" className="fill-accent" />
        <path
          className="fill-accent-foreground"
          d="M9 10h8.2c3 0 4.8 1.4 4.8 3.7 0 1.5-.8 2.6-2.2 3.1 1.8.4 2.8 1.7 2.8 3.4 0 2.5-2 4-5.2 4H9V10Zm3.2 5.6h4.4c1.3 0 2-.6 2-1.5s-.7-1.5-2-1.5h-4.4v3Zm0 6h4.9c1.4 0 2.2-.6 2.2-1.7 0-1-.8-1.6-2.2-1.6h-4.9v3.3Z"
        />
        <circle cx="24" cy="9" r="2.5" className="fill-gold" />
      </svg>
      {withName && <span className="text-[15px] font-semibold tracking-tight">BR Panel</span>}
    </span>
  );
}
