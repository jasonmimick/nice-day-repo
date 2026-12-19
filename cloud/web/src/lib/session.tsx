// SPDX-License-Identifier: Apache-2.0
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, ApiError, onUnauthorized, type Schemas } from '../api'

// The CSRF value stays inside the API client, never in React state.
type Me = Omit<Schemas['Me'], 'csrf'>

interface SessionState {
  status: 'loading' | 'signed_in' | 'signed_out' | 'error'
  me?: Me
  error?: unknown
  reload: () => void
  signOut: () => Promise<void>
}

const Ctx = createContext<SessionState | undefined>(undefined)

export function SessionProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<SessionState['status']>('loading')
  const [me, setMe] = useState<Me>()
  const [error, setError] = useState<unknown>()
  const [tick, setTick] = useState(0)

  useEffect(() => {
    let live = true
    api
      .get('/api/v1/me')
      .then((m) => {
        if (!live) return
        api.setCsrf(m.csrf)
        // Keep the CSRF value only inside the API client, not in React state
        // (context values are visible to React DevTools and any component).
        const { csrf: _csrf, ...rest } = m
        void _csrf
        setMe(rest)
        setStatus('signed_in')
      })
      .catch((e: unknown) => {
        if (!live) return
        api.setCsrf(undefined)
        setMe(undefined)
        if (e instanceof ApiError && e.status === 401) setStatus('signed_out')
        else {
          setError(e)
          setStatus('error')
        }
      })
    return () => {
      live = false
    }
  }, [tick])

  useEffect(() => {
    onUnauthorized(() => {
      api.setCsrf(undefined)
      setMe(undefined)
      setStatus('signed_out')
    })
    return () => onUnauthorized(undefined)
  }, [])

  const reload = useCallback(() => setTick((t) => t + 1), [])
  const signOut = useCallback(async () => {
    try {
      await api.post('/auth/logout')
    } finally {
      api.setCsrf(undefined)
      setMe(undefined)
      setStatus('signed_out')
    }
  }, [])

  const value = useMemo(() => ({ status, me, error, reload, signOut }), [status, me, error, reload, signOut])
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useSession(): SessionState {
  const v = useContext(Ctx)
  if (!v) throw new Error('useSession outside SessionProvider')
  return v
}

/** The signed-in session; only call under a route that requires sign-in. */
export function useMe(): Me {
  const { me } = useSession()
  if (!me) throw new Error('useMe without a session')
  return me
}
