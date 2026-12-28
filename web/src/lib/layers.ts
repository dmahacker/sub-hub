import { newId } from './format'
import { AI_LAYER, copyAIRule as copyRule } from './overlay'
import type { Config, Layer, Target } from './types'

export { AI_LAYER, aiUsesLine } from './overlay'
export const editableLayer = (l: Layer) => !l.feed && l.id !== AI_LAYER

export const aiRulesLink = (section?: string) => `/ai?tab=rules${section ? `&rule=${encodeURIComponent(section)}` : ''}`

// Display only. Never evaluate a generated Mihomo expression in the browser.
export function aiScope(rule: string) {
  if (rule.startsWith('DOMAIN,')) return rule.slice('DOMAIN,'.length)
  if (rule.startsWith('DOMAIN-SUFFIX,')) return `${rule.slice('DOMAIN-SUFFIX,'.length)}（含子域名）`
  const parent = rule.match(/\\\.([a-z0-9-]+(?:\\\.[a-z0-9-]+)+)\$$/i)?.[1].replaceAll('\\.', '.')
  return parent ? `${parent}（${rule.startsWith('DOMAIN-REGEX,^(?>') ? '关键词' : '正则'}）` : 'AI 分流规则'
}

/** A human copy has independent IDs and a higher priority, not shared AI ownership. */
export function copyAIRule(c: Config, section: string, rule: string, name: string, target: Target): Config {
  return copyRule(c, newId(), section, rule, name, target)
}

/** Enables a new layer on every device. Layers edited on the page go on top,
 * subscribed ones right below them, so that the user's own changes win. */
export function addLayer(c: Config, layer: Omit<Layer, 'id'>): { config: Config; id: string } {
  const id = newId()
  const at = layer.feed ? c.layers.findLastIndex((l) => l.feed) + 1 : c.layers.length
  return {
    id,
    config: {
      ...c,
      layers: c.layers.toSpliced(at, 0, { id, ...layer }),
      devices: c.devices.map((d) => ({ ...d, layers: [...(d.layers ?? []), id] })),
    },
  }
}
