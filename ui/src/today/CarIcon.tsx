// CarIcon marks the way to work; the icon font has no car.
export function CarIcon({ size = 15 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
      className="shrink-0"
    >
      <path d="M5.3 17H4a1 1 0 0 1-1-1v-3.200l2-.8 2-4.600A2 2 0 0 1 8.800 6h6.400a2 2 0 0 1 1.800 1.400l2 4.600 2 .8V16a1 1 0 0 1-1 1h-1.300M9.200 17h5.600M5 12h14" />
      <circle cx="7.250" cy="17" r="1.900" />
      <circle cx="16.750" cy="17" r="1.900" />
    </svg>
  );
}
