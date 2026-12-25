// Reads what people paste when they mean a website.

export interface Sites { hosts: string[]; bad: string[] }

const isIPv4 = (s: string) => /^(\d{1,3}\.){3}\d{1,3}$/.test(s)

/** Accepts addresses with or without scheme, path or port, separated by spaces,
 * commas or line breaks. */
export function parseSites(text: string): Sites {
  const out: Sites = { hosts: [], bad: [] }
  for (const word of text.split(/[\s,，、;；]+/).filter(Boolean)) {
    const bare = word.replace(/^(\*|\+)?\./, '')
    let host = ''
    try {
      host = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(bare) ? bare : `http://${bare}`).hostname.replace(/\.$/, '')
    } catch {
      // reported below
    }
    const ok = host.startsWith('[') || isIPv4(host) || /^[a-z0-9_-]+(\.[a-z0-9_-]+)+$/.test(host)
    const list = ok ? out.hosts : out.bad
    const value = ok ? host : word
    if (!list.includes(value)) list.push(value)
  }
  return out
}

/** The rule for a host. Whole sites include every subdomain. */
export function siteRule(host: string, exact = false): string {
  if (host.startsWith('[')) return `IP-CIDR6,${host.slice(1, -1)}/128,no-resolve`
  if (isIPv4(host)) return `IP-CIDR,${host}/32,no-resolve`
  if (exact) return `DOMAIN,${host}`
  const site = host.replace(/^www\./, '')
  return `DOMAIN-SUFFIX,${site.includes('.') ? site : host}`
}

/** Adds the mask that single addresses lack. */
export function ipRule(value: string, resolve: boolean): string {
  const v = value.trim()
  const six = v.includes(':')
  return `${six ? 'IP-CIDR6' : 'IP-CIDR'},${v.includes('/') ? v : `${v}/${six ? 128 : 32}`}${resolve ? '' : ',no-resolve'}`
}
