/** A six-digit code from an authenticator app, as typed (spaces and dashes allowed). */
export function normalizeTotp(input: string): string {
  return input.replace(/[\s-]/g, '')
}

export const isTotpCode = (input: string): boolean => /^\d{6}$/.test(normalizeTotp(input))

/** A recovery code as typed: case and separators do not matter to the server, so only trim it. */
export const normalizeRecoveryCode = (input: string): string => input.trim()

/** The key of an otpauth:// address in groups of four, for typing it by hand. */
export function groupSecret(secret: string): string {
  return secret.replace(/\s+/g, '').replace(/(.{4})/g, '$1 ').trim()
}
