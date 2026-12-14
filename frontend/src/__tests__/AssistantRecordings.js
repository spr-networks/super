import fs from 'fs'
import path from 'path'

import {
  recordingTurns,
  replayTurn
} from 'components/Assistant/sessionRecorder'

const directory = path.join(__dirname, 'assistant-recordings')
const files = fs.existsSync(directory)
  ? fs
      .readdirSync(directory)
      .filter((name) => name.endsWith('.json'))
      .sort()
  : []

const cases = files.flatMap((file) =>
  recordingTurns(
    JSON.parse(fs.readFileSync(path.join(directory, file), 'utf8'))
  ).map((turn, index) => ({ file, index, turn }))
)

const title = ({ file, index, turn }) =>
  `${file} #${index + 1} [${turn.verdict || 'unrated'}] "${turn.userText}"`

const REAL_TIMERS = [
  'nextTick',
  'setImmediate',
  'clearImmediate',
  'setInterval',
  'clearInterval',
  'setTimeout',
  'clearTimeout',
  'queueMicrotask',
  'hrtime',
  'performance'
]

if (!cases.length) {
  test.todo(
    'add downloaded Ask SPR recordings to src/__tests__/assistant-recordings'
  )
}

for (const entry of cases) {
  const { turn } = entry
  const expected =
    turn.expected || (turn.verdict === 'yes' ? turn.outcome : null)
  if (!expected) {
    test.todo(
      `${title(entry)}${turn.note ? ` expected: ${turn.note}` : ''} (add "expected" to replay it)`
    )
    continue
  }

  test(title(entry), async () => {
    const api = process.env.REACT_APP_API
    const generation = process.env.REACT_APP_SPR_ASSISTANT_GENERATION
    delete process.env.REACT_APP_API
    if (turn.generation)
      process.env.REACT_APP_SPR_ASSISTANT_GENERATION = turn.generation
    else delete process.env.REACT_APP_SPR_ASSISTANT_GENERATION
    jest.useFakeTimers({
      now: new Date(turn.startedAt),
      advanceTimers: true,
      doNotFake: REAL_TIMERS
    })
    try {
      const replay = await replayTurn(turn)

      expect(replay.unmatched).toEqual([])
      if (turn.expected) expect(replay.outcome).toMatchObject(turn.expected)
      else expect(replay.outcome).toEqual(turn.outcome)
    } finally {
      jest.useRealTimers()
      if (api === undefined) delete process.env.REACT_APP_API
      else process.env.REACT_APP_API = api
      if (generation === undefined)
        delete process.env.REACT_APP_SPR_ASSISTANT_GENERATION
      else process.env.REACT_APP_SPR_ASSISTANT_GENERATION = generation
    }
  })
}
