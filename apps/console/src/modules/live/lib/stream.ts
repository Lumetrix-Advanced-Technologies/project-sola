import { useEffect, useReducer, useRef } from 'react'
import { live, type LiveClaim, type LiveComment, type LiveFeed, type LiveSession, type LiveStats, type LiveStreamEvent } from '@owletly/sdk/modules/live'
import { useAuthStore, useOwletlyClient } from '@owletly/sdk/react'

/** Drop and reopen the stream when nothing, not even a keep-alive (every 15 s), arrived for this long. */
const IDLE_TIMEOUT_MS = 22_000

/** How many comments the control room keeps in memory (older ones load on demand from the list API). */
export const MAX_COMMENTS = 400

export type StreamStatus = 'connecting' | 'open' | 'reconnecting' | 'ended' | 'failed'

interface LiveRoomState {
  status: StreamStatus
  /** HTTP status when the stream was refused (404, 403…). */
  failure: number | null
  session: LiveSession | null
  stats: LiveStats | null
  /** Newest first. */
  comments: LiveComment[]
  claims: LiveClaim[]
  /** Ids that arrived after the first snapshot (the feed marks them once). */
  fresh: Set<string>
  lastEventAt: number | null
  snapshotAt: number | null
}

type RoomAction =
  | { type: 'event'; event: LiveStreamEvent; at: number }
  | { type: 'merge'; comments?: LiveComment[]; claims?: LiveClaim[]; older?: boolean }
  | { type: 'status'; status: StreamStatus; failure?: number | null }
  /** A session this page just changed (start, end, on-screen product): shown at once, the stream confirms it. */
  | { type: 'session'; session: LiveSession }
  | { type: 'reset' }

export const INITIAL_ROOM: LiveRoomState = {
  status: 'connecting',
  failure: null,
  session: null,
  stats: null,
  comments: [],
  claims: [],
  fresh: new Set(),
  lastEventAt: null,
  snapshotAt: null,
}

function byTimeDesc<T extends { id: string }>(time: (x: T) => string) {
  return (a: T, b: T) => {
    const d = Date.parse(time(b)) - Date.parse(time(a))
    return d !== 0 ? d : a.id < b.id ? 1 : -1
  }
}

const commentOrder = byTimeDesc<LiveComment>((c) => c.commented_at)
const claimOrder = byTimeDesc<LiveClaim>((c) => c.created_at)

/** Upsert by id, keeping the highest rev (the stream may repeat rows inside its 3 s overlap window). */
export function upsertRows<T extends { id: string; rev: number }>(rows: T[], incoming: T[], order: (a: T, b: T) => number, cap = Infinity): T[] {
  if (incoming.length === 0) return rows
  const map = new Map(rows.map((r) => [r.id, r]))
  let changed = false
  for (const r of incoming) {
    const cur = map.get(r.id)
    if (!cur || r.rev >= cur.rev) {
      map.set(r.id, r)
      changed = true
    }
  }
  if (!changed) return rows
  const out = [...map.values()].sort(order)
  return out.length > cap ? out.slice(0, cap) : out
}

function withFresh(fresh: Set<string>, ids: string[]): Set<string> {
  if (ids.length === 0) return fresh
  const next = new Set(fresh)
  for (const id of ids) next.add(id)
  // keep the set small: only recent arrivals need a highlight
  if (next.size > 200) return new Set([...next].slice(-100))
  return next
}

export function roomReducer(state: LiveRoomState, action: RoomAction): LiveRoomState {
  switch (action.type) {
    case 'reset':
      return INITIAL_ROOM
    case 'session':
      return !state.session || action.session.rev >= state.session.rev ? { ...state, session: action.session } : state
    case 'status':
      return { ...state, status: action.status, failure: action.failure ?? (action.status === 'failed' ? state.failure : null) }
    case 'merge':
      return {
        ...state,
        comments: upsertRows(state.comments, action.comments ?? [], commentOrder, action.older ? Infinity : MAX_COMMENTS),
        claims: upsertRows(state.claims, action.claims ?? [], claimOrder),
      }
    case 'event': {
      const e = action.event
      const base = { ...state, lastEventAt: action.at, status: state.status === 'ended' ? state.status : ('open' as StreamStatus) }
      switch (e.type) {
        case 'snapshot': {
          const f: LiveFeed = e.data
          const first = state.snapshotAt === null
          return {
            ...base,
            session: f.session ?? state.session,
            stats: f.stats ?? state.stats,
            comments: upsertRows(state.comments, f.comments ?? [], commentOrder, MAX_COMMENTS),
            claims: upsertRows(state.claims, f.claims ?? [], claimOrder),
            snapshotAt: first ? action.at : state.snapshotAt,
          }
        }
        case 'session':
          return { ...base, session: e.data }
        case 'stats':
          return { ...base, stats: e.data }
        case 'comment': {
          const isNew = !state.comments.some((c) => c.id === e.data.id)
          return {
            ...base,
            comments: upsertRows(state.comments, [e.data], commentOrder, MAX_COMMENTS),
            fresh: isNew && state.snapshotAt !== null ? withFresh(state.fresh, [e.data.id]) : state.fresh,
          }
        }
        case 'claim': {
          const isNew = !state.claims.some((c) => c.id === e.data.id)
          return {
            ...base,
            claims: upsertRows(state.claims, [e.data], claimOrder),
            fresh: isNew && state.snapshotAt !== null ? withFresh(state.fresh, [e.data.id]) : state.fresh,
          }
        }
        case 'end':
          return { ...base, status: e.data.reason === 'session_ended' ? 'ended' : state.status }
      }
      return state
    }
  }
}

/** "live stream: HTTP 404" (the SDK's error) → 404. */
function httpStatusOf(err: unknown): number | null {
  const m = /HTTP (\d{3})/.exec(err instanceof Error ? err.message : String(err))
  return m ? Number(m[1]) : null
}

/**
 * Follows a session over Server-Sent Events (GET /v1/live/sessions/{id}/stream) and folds every event into one
 * state: newest-first comments, claims, stats and the session itself. Reconnects from the last event id (SDK:
 * Last-Event-ID on the same origin, ?since= across origins); a refused stream (4xx other than 408/429) stops instead of retrying forever.
 * `reconnectKey`: change it to drop the connection and start over (the "Reconnect" button after a refusal).
 */
export function useLiveRoom(sessionId: string | undefined, enabled = true, reconnectKey = 0) {
  const client = useOwletlyClient()
  const auth = useAuthStore()
  const [state, dispatch] = useReducer(roomReducer, INITIAL_ROOM)
  const statusRef = useRef<StreamStatus>('connecting')

  useEffect(() => {
    if (!sessionId || !enabled) return
    const ctl = new AbortController()
    dispatch({ type: 'reset' })
    statusRef.current = 'connecting'
    void live
      .stream(client, sessionId, {
        getToken: () => auth.getToken(),
        signal: ctl.signal,
        // keep-alives arrive every 15 s; a connection silent for longer died somewhere on the way (owletly-core closes
        // SSE at its 60 s write timeout, and a proxy may keep the browser side open): replace it
        idleTimeoutMs: IDLE_TIMEOUT_MS,
        onActivity: () => {
          if (statusRef.current === 'reconnecting' || statusRef.current === 'connecting') {
            statusRef.current = 'open'
            dispatch({ type: 'status', status: 'open' })
          }
        },
        onEvent: (event) => {
          if (event.type === 'end' && event.data.reason === 'session_ended') statusRef.current = 'ended'
          else if (statusRef.current !== 'ended') statusRef.current = 'open'
          dispatch({ type: 'event', event, at: Date.now() })
        },
        onError: (err) => {
          const code = httpStatusOf(err)
          if (code !== null && code >= 400 && code < 500 && code !== 408 && code !== 429) {
            statusRef.current = 'failed'
            dispatch({ type: 'status', status: 'failed', failure: code })
            ctl.abort()
            return
          }
          statusRef.current = 'reconnecting'
          dispatch({ type: 'status', status: 'reconnecting' })
        },
      })
      .then(() => {
        if (!ctl.signal.aborted && statusRef.current !== 'failed') dispatch({ type: 'status', status: 'ended' })
      })
    return () => ctl.abort()
  }, [client, auth, sessionId, enabled, reconnectKey])

  return { state, dispatch }
}
