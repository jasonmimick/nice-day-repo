// SPDX-License-Identifier: Apache-2.0
import '@testing-library/jest-dom/vitest'
import { cleanup } from '@testing-library/react'
import { afterEach } from 'vitest'

afterEach(() => cleanup())

// jsdom has no layout; the shell scrolls to top on navigation.
window.scrollTo = (() => {}) as typeof window.scrollTo
