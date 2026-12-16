// A node's position (ADR-0040) as the admin forms edit it.

/**
 * A latitude or longitude input as the API takes it: empty is null (no
 * position, or remove it when both are empty), anything else a number. The
 * API checks the range and that both are given together.
 */
export function coordinate(v: string): number | null {
  const s = v.trim();
  return s === "" ? null : Number(s);
}

/** The text a form shows for a stored coordinate. */
export function coordinateText(v: number | null | undefined): string {
  return v == null ? "" : String(v);
}
