export interface VerificationProfile {
  readonly verification?: {
    readonly state?: string
  }
}

/** Reports whether the account has an address whose proof is still outstanding. */
export function contactVerificationPending(
  profile: VerificationProfile,
): boolean {
  return profile.verification?.state === 'pending'
}

/** Reports whether the account has no email address at all. */
export function contactEmailMissing(profile: VerificationProfile): boolean {
  return profile.verification?.state === 'none'
}
