/** A scratch card number: exactly 12 digits (ADR-0031). */
export const CARD_DIGITS = 12;

/** The digits of what was typed, at most 12; spaces and dashes are dropped. */
export function cardDigits(input: string): string {
  return input.replace(/\D/g, "").slice(0, CARD_DIGITS);
}

/** Groups of four for reading: "1234 5678 9012". */
export function formatCard(input: string): string {
  return cardDigits(input).replace(/(\d{4})(?=\d)/g, "$1 ");
}
