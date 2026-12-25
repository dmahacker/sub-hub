const key = 'subhub-guide-hidden'

/** Storage can be unavailable, for example in private windows. */
export function guideHidden(): boolean {
  try {
    return localStorage.getItem(key) === '1'
  } catch {
    return false
  }
}

export function hideGuide(hidden: boolean) {
  try {
    if (hidden) localStorage.setItem(key, '1')
    else localStorage.removeItem(key)
  } catch {
    // only a convenience
  }
}
