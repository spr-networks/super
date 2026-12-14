import { getApiURL, setApiReadCache, setApiResponseRecorder } from 'api/API'
import { redactOperationData, secretKey } from './assistantOperations'
import { runUIAssistantTurn } from './assistantUiAgent'

export const RECORDING_FORMAT = 'spr-assistant-recording'
export const RECORDING_VERSION = 1
export const VERDICTS = ['yes', 'maybe', 'no']

const memory = { sessions: [], session: null, pending: new Set() }

const newId = () =>
  globalThis.crypto?.randomUUID?.() ||
  `${Date.now()}-${Math.random().toString(16).slice(2)}`

const clone = (value) =>
  value === undefined ? undefined : JSON.parse(JSON.stringify(value))

export const scrubRecorded = (value, key = '') => {
  if (Array.isArray(value)) return value.map((item) => scrubRecorded(item, key))
  if (value && typeof value === 'object') {
    return Object.fromEntries(
      Object.entries(value).map(([name, item]) => [
        name,
        scrubRecorded(item, name)
      ])
    )
  }
  if (typeof value !== 'string') return value
  if (value && secretKey.test(key)) return '[redacted]'
  return redactOperationData(value)
}

const scrubText = (text) => {
  try {
    return JSON.stringify(scrubRecorded(JSON.parse(text)))
  } catch (error) {
    return redactOperationData(text)
  }
}

const relativePath = (url, base) =>
  (base && url.startsWith(base)
    ? url.slice(base.length)
    : url.replace(/^[a-z][a-z0-9+.-]*:\/\/[^/]+/i, '')
  )
    .replace(/\/\/+/g, '/')
    .replace(/^\//, '')

const recordedApiCall = async ({
  method,
  url,
  base,
  body,
  response,
  status,
  error
}) => {
  const call = { method, path: redactOperationData(relativePath(url, base)) }
  if (method !== 'GET' && typeof body === 'string')
    call.requestBody = scrubText(body)
  if (error) return { ...call, error: redactOperationData(error) }
  return {
    ...call,
    status,
    contentType: response?.headers?.get('Content-Type') || '',
    body: response ? scrubText(await response.text()) : ''
  }
}

const contextSnapshot = (context = {}) => {
  const { ui, ...rest } = context
  return scrubRecorded(
    clone({
      ...rest,
      ...(typeof ui?.assistantState === 'function'
        ? { assistantState: ui.assistantState() }
        : {})
    })
  )
}

const replayContext = (snapshot = {}) => {
  const { assistantState, ...rest } = snapshot
  return {
    ...rest,
    ...(assistantState ? { ui: { assistantState: () => assistantState } } : {})
  }
}

export const turnOutcome = (response) => {
  const prepared = response?.preparedProposal
  return clone({
    kind: response?.kind,
    message: response?.message,
    status: response?.receipt?.status,
    reads: Array.isArray(response?.observations)
      ? response.observations.map((read) => ({
          operation: read.operation,
          ...(read.error ? { failed: true } : {})
        }))
      : undefined,
    proposal: response?.proposal,
    prepared: prepared && {
      operationId: prepared.operationId,
      noChange: prepared.noChange,
      summary: prepared.summary,
      before: prepared.before,
      after: prepared.after
    },
    workflow: response?.workflow && {
      operation: response.workflow.operation,
      route: response.workflow.route
    }
  })
}

export const errorOutcome = (error) => ({
  kind: 'error',
  error: error?.message || String(error),
  ...(error?.assistantFailure
    ? { assistantFailure: error.assistantFailure }
    : {})
})

const currentSession = () => {
  if (!memory.session) {
    memory.session = {
      id: newId(),
      startedAt: new Date().toISOString(),
      turns: []
    }
    memory.sessions.push(memory.session)
  }
  return memory.session
}

export const startRecordingSession = () => {
  memory.session = null
}

export const recordedTurns = () =>
  memory.sessions.flatMap((session) => session.turns)

export const recordedTurn = (id) =>
  recordedTurns().find((turn) => turn.id === id)

export const clearRecording = () => {
  memory.sessions = []
  memory.session = null
}

export const rateTurn = (id, { verdict, note } = {}) => {
  const turn = recordedTurn(id)
  if (!turn) return
  if (verdict !== undefined)
    turn.verdict = VERDICTS.includes(verdict) ? verdict : null
  if (note !== undefined) turn.note = String(note)
}

export const recordTurn = ({
  engine,
  userText,
  modelUserText = userText,
  history = [],
  context,
  taskMode = true,
  model = {}
}) => {
  const turn = {
    id: newId(),
    startedAt: new Date().toISOString(),
    model,
    generation: process.env.REACT_APP_SPR_ASSISTANT_GENERATION || '',
    capabilities: clone(engine?.capabilities) ?? null,
    taskMode,
    userText,
    modelUserText,
    history: clone(history),
    context: contextSnapshot(context),
    modelCalls: [],
    apiCalls: [],
    outcome: null,
    verdict: null,
    note: ''
  }
  currentSession().turns.push(turn)

  const recorder = (entry) => {
    const index = turn.apiCalls.push(null) - 1
    const pending = recordedApiCall(entry).then(
      (call) => {
        turn.apiCalls[index] = call
      },
      (error) => {
        turn.apiCalls[index] = {
          method: entry.method,
          error: redactOperationData(error?.message || String(error))
        }
      }
    )
    memory.pending.add(pending)
    pending.finally(() => memory.pending.delete(pending))
  }
  setApiResponseRecorder(recorder)

  const create = async (request) => {
    const call = { request: clone(request) }
    turn.modelCalls.push(call)
    try {
      const output = await engine.chat.completions.create(request)
      call.output = clone(output)
      return output
    } catch (error) {
      call.error = error?.message || String(error)
      throw error
    }
  }
  const chat = { completions: { create } }

  let settled = false
  const settle = (outcome) => {
    if (settled) return
    settled = true
    setApiResponseRecorder(null)
    turn.outcome = outcome
    turn.finishedAt = new Date().toISOString()
  }

  return {
    id: turn.id,
    engine: new Proxy(engine, {
      get: (target, key) => (key === 'chat' ? chat : Reflect.get(target, key))
    }),
    finish: (response) => settle(turnOutcome(response)),
    fail: (error) => settle(errorOutcome(error))
  }
}

export const recordingDocument = async () => {
  await Promise.allSettled([...memory.pending])
  return {
    format: RECORDING_FORMAT,
    version: RECORDING_VERSION,
    exportedAt: new Date().toISOString(),
    sessions: clone(memory.sessions)
  }
}

export const recordingFileName = (date = new Date()) =>
  `spr-assistant-recording-${date.toISOString().replace(/[:.]/g, '-')}.json`

export const downloadRecording = async () => {
  const recording = await recordingDocument()
  const blob = new Blob([JSON.stringify(recording, null, 2)], {
    type: 'application/json'
  })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = recordingFileName()
  document.body.appendChild(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}

export const recordingTurns = (recording) => {
  if (recording?.format !== RECORDING_FORMAT)
    throw new Error('Not an Ask SPR recording')
  if (recording.version > RECORDING_VERSION)
    throw new Error(
      `Unsupported Ask SPR recording version ${recording.version}`
    )
  return (recording.sessions || []).flatMap((session) => session.turns || [])
}

const NO_BODY_STATUSES = [101, 204, 205, 304]

export const replayTurn = async (turn, { run = runUIAssistantTurn } = {}) => {
  let modelCalls = 0
  const engine = {
    capabilities: turn.capabilities ?? undefined,
    chat: {
      completions: {
        create: async () => {
          const call = turn.modelCalls[modelCalls]
          modelCalls += 1
          if (!call) throw new Error('The recording has no more model outputs')
          if (call.error) throw new Error(call.error)
          return clone(call.output)
        }
      }
    }
  }

  const calls = turn.apiCalls
    .filter((call) => call?.path !== undefined)
    .map((call) => ({ ...call, used: false }))
  const unmatched = []
  const take = (method, path) => {
    const bare = path.split('?')[0]
    const same = (call) => call.method === method && call.path === path
    const near = (call) =>
      call.method === method && call.path.split('?')[0] === bare
    const found =
      calls.find((call) => !call.used && same(call)) ||
      calls.find((call) => !call.used && near(call)) ||
      calls.findLast(same) ||
      calls.findLast(near)
    if (found) found.used = true
    return found
  }
  const replayFetch = async (url, options = {}) => {
    const method = (options.method || 'GET').toUpperCase()
    const path = relativePath(String(url), getApiURL())
    const call = take(method, path)
    if (!call) {
      unmatched.push(`${method} ${path}`)
      throw new Error(`The recording has no response for ${method} ${path}`)
    }
    if (call.error) throw new Error(call.error)
    return new Response(
      NO_BODY_STATUSES.includes(call.status) ? null : (call.body ?? ''),
      {
        status: call.status,
        headers: call.contentType ? { 'Content-Type': call.contentType } : {}
      }
    )
  }

  const realFetch = globalThis.fetch
  globalThis.fetch = replayFetch
  setApiReadCache(true)
  let outcome
  try {
    outcome = turnOutcome(
      await run({
        engine,
        history: turn.history || [],
        userText: turn.modelUserText ?? turn.userText,
        context: replayContext(turn.context),
        taskMode: turn.taskMode !== false
      })
    )
  } catch (error) {
    outcome = errorOutcome(error)
  } finally {
    globalThis.fetch = realFetch
    setApiReadCache(false)
  }
  return { outcome, unmatched, modelCalls }
}
