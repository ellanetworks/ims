export const NOT_ALLOWED = "Not allowed for your role";

export const reasonUnless = (allowed: boolean): string | undefined =>
  allowed ? undefined : NOT_ALLOWED;
