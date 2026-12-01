import { createContext, useContext } from 'react'

export interface PaletteApi {
  open: () => void
}

export const PaletteContext = createContext<PaletteApi>({ open: () => {} })

/** Open the shell's command palette from any page. */
export function usePalette(): PaletteApi {
  return useContext(PaletteContext)
}
