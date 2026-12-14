import { setApiReadCache } from 'api/API'
import { runUIAssistantTurn } from 'components/Assistant/assistantUiAgent'
import {
  clearRecording,
  rateTurn,
  recordedTurn,
  recordingDocument,
  recordingTurns,
  recordTurn,
  replayTurn,
  startRecordingSession
} from 'components/Assistant/sessionRecorder'

const tablet = {
  MAC: '02:00:00:00:00:01',
  Name: 'Tablet',
  RecentIP: '192.168.2.40',
  Policies: ['wan', 'dns'],
  Groups: [],
  DeviceTags: [],
  PSKEntry: { Type: 'sae', Psk: 'hunter2-secret' }
}

const decisionEngine = (decisions) => ({
  capabilities: { nativeTools: false },
  chat: {
    completions: {
      create: jest.fn(async () => ({
        choices: [{ message: { content: JSON.stringify(decisions.shift()) } }]
      }))
    }
  }
})

const listDecisions = () => [
  { kind: 'tool_call', tool: 'list_devices', arguments: {} },
  { kind: 'message', message: 'You have 1 device: Tablet at 192.168.2.40.' }
]

const routerFetch = () =>
  jest.fn(async (url) => {
    if (String(url).endsWith('/devices')) {
      return new Response(JSON.stringify({ [tablet.MAC]: tablet }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' }
      })
    }
    return new Response('not found', { status: 404 })
  })

const recordListTurn = async (userText = 'What devices do I have?') => {
  const engine = decisionEngine(listDecisions())
  const recording = recordTurn({
    engine,
    userText,
    history: [{ role: 'assistant', content: 'Hello' }],
    context: {
      isPlusDisabled: true,
      ui: { assistantState: () => ({ modelId: 'test-model' }) }
    },
    model: { key: 'test-model', contextTokens: 4096 }
  })
  setApiReadCache(true)
  try {
    recording.finish(
      await runUIAssistantTurn({
        engine: recording.engine,
        history: [{ role: 'assistant', content: 'Hello' }],
        userText,
        context: { isPlusDisabled: true },
        taskMode: true
      })
    )
  } catch (error) {
    recording.fail(error)
  } finally {
    setApiReadCache(false)
  }
  return { recording, engine }
}

let realFetch
let realAPI
beforeEach(() => {
  realFetch = global.fetch
  realAPI = process.env.REACT_APP_API
  delete process.env.REACT_APP_API
  global.fetch = routerFetch()
  clearRecording()
})
afterEach(() => {
  global.fetch = realFetch
  if (realAPI === undefined) delete process.env.REACT_APP_API
  else process.env.REACT_APP_API = realAPI
})

test('records the model calls, router responses and outcome of a turn', async () => {
  const { recording, engine } = await recordListTurn()
  const [turn] = recordingTurns(await recordingDocument())

  expect(turn.id).toBe(recording.id)
  expect(engine.chat.completions.create).toHaveBeenCalledTimes(2)
  expect(turn.modelCalls).toHaveLength(2)
  expect(turn.modelCalls[0].request.messages.at(-1)).toEqual({
    role: 'user',
    content: 'What devices do I have?'
  })
  expect(turn.apiCalls).toEqual([
    expect.objectContaining({
      method: 'GET',
      path: 'devices',
      status: 200,
      contentType: 'application/json'
    })
  ])
  expect(turn.outcome).toEqual({
    kind: 'message',
    message: 'You have 1 device: Tablet at 192.168.2.40.',
    status: 'observed',
    reads: [{ operation: 'list_devices' }]
  })
  expect(turn.context).toEqual({
    isPlusDisabled: true,
    assistantState: { modelId: 'test-model' }
  })
  expect(turn.model).toEqual({ key: 'test-model', contextTokens: 4096 })
  expect(turn.verdict).toBeNull()
})

test('redacts secret values from recorded router data but keeps the rest', async () => {
  await recordListTurn()
  const recording = JSON.stringify(await recordingDocument())

  expect(recording).not.toContain('hunter2-secret')
  const [turn] = recordingTurns(JSON.parse(recording))
  expect(JSON.parse(turn.apiCalls[0].body)[tablet.MAC].PSKEntry).toEqual({
    Type: 'sae',
    Psk: '[redacted]'
  })
})

test('a downloaded recording replays to the same outcome without the router or the model', async () => {
  await recordListTurn()
  const [turn] = recordingTurns(
    JSON.parse(JSON.stringify(await recordingDocument()))
  )
  global.fetch = jest.fn(async () => {
    throw new Error('replay reached the network')
  })

  const replay = await replayTurn(turn)

  expect(global.fetch).not.toHaveBeenCalled()
  expect(replay.unmatched).toEqual([])
  expect(replay.modelCalls).toBe(2)
  expect(replay.outcome).toEqual(turn.outcome)
})

test('replay reports router reads the recording cannot answer', async () => {
  await recordListTurn()
  const [turn] = recordingTurns(await recordingDocument())

  const replay = await replayTurn({ ...turn, apiCalls: [] })

  expect(replay.unmatched).toEqual(['GET devices'])
  expect(replay.outcome).toEqual(
    expect.objectContaining({
      status: 'incomplete',
      reads: [{ operation: 'list_devices', failed: true }]
    })
  )
})

test('replay fails when the code asks the model for more than was recorded', async () => {
  await recordListTurn()
  const [turn] = recordingTurns(await recordingDocument())

  const replay = await replayTurn({
    ...turn,
    modelCalls: turn.modelCalls.slice(0, 1)
  })

  expect(replay.outcome.kind).toBe('error')
})

test('stores a yes, maybe or no rating with an optional note', async () => {
  const { recording } = await recordListTurn()

  rateTurn(recording.id, { verdict: 'no' })
  rateTurn(recording.id, {
    note: 'Expected the tablet to be listed with its group.'
  })
  expect(recordedTurn(recording.id)).toEqual(
    expect.objectContaining({
      verdict: 'no',
      note: 'Expected the tablet to be listed with its group.'
    })
  )

  rateTurn(recording.id, { verdict: 'maybe' })
  expect(recordedTurn(recording.id).verdict).toBe('maybe')
  rateTurn(recording.id, { verdict: 'perhaps' })
  expect(recordedTurn(recording.id).verdict).toBeNull()
})

test('a new chat starts a new recorded session', async () => {
  await recordListTurn('first')
  await recordListTurn('second')
  startRecordingSession()
  await recordListTurn('third')

  const recording = await recordingDocument()

  expect(recording).toEqual(
    expect.objectContaining({ format: 'spr-assistant-recording', version: 1 })
  )
  expect(
    recording.sessions.map((session) =>
      session.turns.map((turn) => turn.userText)
    )
  ).toEqual([['first', 'second'], ['third']])
})

test('only Ask SPR recordings are accepted for replay', () => {
  expect(() => recordingTurns({ sessions: [] })).toThrow(
    'Not an Ask SPR recording'
  )
  expect(() =>
    recordingTurns({
      format: 'spr-assistant-recording',
      version: 99,
      sessions: []
    })
  ).toThrow('Unsupported Ask SPR recording version 99')
})
