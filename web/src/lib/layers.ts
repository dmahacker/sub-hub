import { newId } from './format'
import type { Config, Layer } from './types'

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
