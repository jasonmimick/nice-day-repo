// SPDX-License-Identifier: Apache-2.0
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'

export interface Query<T> {
  data: T | undefined
  error: unknown
  loading: boolean
  reload: () => void
  setData: (v: T) => void
}

/** Minimal data loader: runs `fn` when `key` changes, drops stale responses. */
export function useQuery<T>(fn: () => Promise<T>, key: unknown[]): Query<T> {
  const [data, setData] = useState<T>()
  const [error, setError] = useState<unknown>()
  const [loading, setLoading] = useState(true)
  const [tick, setTick] = useState(0)
  const fnRef = useRef(fn)
  useLayoutEffect(() => {
    fnRef.current = fn
  })
  const k = JSON.stringify(key)

  useEffect(() => {
    let live = true
    setLoading(true)
    setError(undefined)
    fnRef
      .current()
      .then((d) => live && setData(d))
      .catch((e: unknown) => live && setError(e))
      .finally(() => live && setLoading(false))
    return () => {
      live = false
    }
  }, [k, tick])

  const reload = useCallback(() => setTick((t) => t + 1), [])
  return { data, error, loading, reload, setData }
}
