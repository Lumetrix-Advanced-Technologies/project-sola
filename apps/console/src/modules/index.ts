/**
 * Console module registry. One line per module; each module team owns `./<id>/` and its `routes.tsx`.
 * The shell builds the router, sidebar and command palette from this list.
 */
import type { ConsoleModule } from './types'
import books from './books/routes'
import stock from './stock/routes'
import pos from './pos/routes'
import closer from './closer/routes'
import crm from './crm/routes'
import sales from './sales/routes'
import checkout from './checkout/routes'
import shield from './shield/routes'
import live from './live/routes'
import pulse from './pulse/routes'
import try_ from './try/routes'
import play from './play/routes'
import edu from './edu/routes'
import payments from './payments/routes'
import billing from './billing/routes'
import connect from './connect/routes'
import developer from './developer/routes'
import pilot from './pilot/routes'

export const MODULES: readonly ConsoleModule[] = [books, stock, pos, closer, crm, sales, checkout, shield, live, pulse, try_, play, edu, payments, billing, connect, developer, pilot]

export type { ConsoleModule, ConsoleNavItem, ConsoleModuleId } from './types'
export { defineModule } from './types'
