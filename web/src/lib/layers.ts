import { newId } from './format'
import type { Config, Layer } from './types'

/** Puts a new layer on top and enables it on every device. */
export function addLayer(c: Config, layer: Omit<Layer, 'id'>): { config: Config; id: string } {
  const id = newId()
  return {
    id,
    config: {
      ...c,
      layers: [...c.layers, { id, ...layer }],
      devices: c.devices.map((d) => ({ ...d, layers: [...(d.layers ?? []), id] })),
    },
  }
}
