// SPDX-License-Identifier: Apache-2.0
import { createClient } from './client'

let unauthorizedHandler: (() => void) | undefined

/** The console's one API client. Same origin as the console (served by `cloud api`). */
export const api = createClient({ onUnauthorized: () => unauthorizedHandler?.() })

export function onUnauthorized(fn: (() => void) | undefined) {
  unauthorizedHandler = fn
}

export { ApiError, isSafeRedirect } from './client'
export type { Schemas } from './client'
