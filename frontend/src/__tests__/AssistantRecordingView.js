import React from 'react'
import { fireEvent, render, screen, waitFor } from 'test-utils'

import { AlertContext } from 'AppContext'
import Assistant, { clearAssistantMemory } from 'views/Assistant/Assistant.web'
import {
  clearRecording,
  recordedTurns
} from 'components/Assistant/sessionRecorder'

const mockLoadWebLLM = jest.fn()
const mockIsModelCached = jest.fn()

jest.mock('components/Assistant/webllmModels.web', () => ({
  ...jest.requireActual('components/Assistant/webllmModels.web'),
  isWebLLMModelCached: (...arguments_) => mockIsModelCached(...arguments_),
  loadWebLLM: (...arguments_) => mockLoadWebLLM(...arguments_)
}))

const listingEngine = () => {
  const decisions = []
  return {
    unload: jest.fn().mockResolvedValue(),
    resetChat: jest.fn().mockResolvedValue(),
    chat: {
      completions: {
        create: jest.fn(async () => {
          if (!decisions.length) {
            decisions.push(
              { kind: 'tool_call', tool: 'list_devices', arguments: {} },
              { kind: 'message', message: 'You have a few devices.' }
            )
          }
          return {
            choices: [
              { message: { content: JSON.stringify(decisions.shift()) } }
            ]
          }
        })
      }
    }
  }
}

const alerts = { error: jest.fn(), success: jest.fn() }

const renderReady = async () => {
  mockIsModelCached.mockImplementation((model) =>
    Promise.resolve(model.key === 'lfm3-1.7b')
  )
  mockLoadWebLLM.mockResolvedValue(listingEngine())
  render(
    <AlertContext.Provider value={alerts}>
      <Assistant />
    </AlertContext.Provider>
  )
  await screen.findByText('supernetworks/LFM3-1.7B-Ask-SPR-GGUF ready')
}

const ask = async (text) => {
  fireEvent.changeText(screen.getByLabelText('Message Ask SPR'), text)
  fireEvent.press(screen.getByText('Send', { includeHiddenElements: true }))
  await screen.findByText('You have a few devices.')
}

beforeEach(() => {
  clearAssistantMemory()
  clearRecording()
  mockLoadWebLLM.mockReset()
  mockIsModelCached.mockReset().mockResolvedValue(false)
  alerts.error.mockReset()
  window.localStorage.data = {}
  window.localStorage.setItem('spr-assistant/terminal-v1', 'off')
})

test('answers are not recorded or rated unless recording is on', async () => {
  await renderReady()
  await ask('What devices do I have?')

  expect(screen.queryByText('Did this task succeed?')).toBeNull()
  expect(screen.queryByLabelText('Download recording')).toBeNull()
  expect(recordedTurns()).toEqual([])
})

test('recording is turned on in settings and stays on', async () => {
  await renderReady()

  fireEvent.press(screen.getByRole('button', { name: 'Settings' }))
  fireEvent.press(screen.getByText('Start recording'))

  expect(screen.getByText('Stop recording')).toBeTruthy()
  expect(window.localStorage.getItem('spr-assistant/debug-recording-v1')).toBe(
    'on'
  )
  expect(screen.getByText('Recording (0)')).toBeTruthy()
})

test('a recorded answer is rated yes, maybe or no with an optional note', async () => {
  window.localStorage.setItem('spr-assistant/debug-recording-v1', 'on')
  await renderReady()
  await ask('What devices do I have?')

  expect(await screen.findByText('Did this task succeed?')).toBeTruthy()
  expect(screen.getByText('Recording (1)')).toBeTruthy()
  const [turn] = recordedTurns()
  expect(turn).toEqual(
    expect.objectContaining({
      userText: 'What devices do I have?',
      verdict: null
    })
  )
  expect(turn.outcome).toEqual(
    expect.objectContaining({
      kind: 'message',
      message: 'You have a few devices.'
    })
  )
  expect(
    turn.apiCalls.map(({ method, path }) => `${method} ${path}`)
  ).toContain('GET devices')
  expect(turn.modelCalls).toHaveLength(2)

  expect(screen.queryByLabelText('What did you expect instead')).toBeNull()
  fireEvent.press(screen.getByLabelText('Task succeeded: No'))
  fireEvent.changeText(
    screen.getByLabelText('What did you expect instead'),
    'I expected each device listed by name.'
  )
  expect(recordedTurns()[0]).toEqual(
    expect.objectContaining({
      verdict: 'no',
      note: 'I expected each device listed by name.'
    })
  )

  fireEvent.press(screen.getByLabelText('Task succeeded: Maybe'))
  expect(screen.getByLabelText('What did you expect instead').props.value).toBe(
    'I expected each device listed by name.'
  )
  expect(recordedTurns()[0].verdict).toBe('maybe')

  fireEvent.press(screen.getByLabelText('Task succeeded: Yes'))
  expect(screen.queryByLabelText('What did you expect instead')).toBeNull()
  expect(recordedTurns()[0].verdict).toBe('yes')
})

test('a recorded answer can be rated in the terminal view too', async () => {
  window.localStorage.setItem('spr-assistant/debug-recording-v1', 'on')
  window.localStorage.setItem('spr-assistant/terminal-v1', 'on')
  await renderReady()

  fireEvent.changeText(
    screen.getByLabelText('Assistant command line'),
    'What devices do I have?'
  )
  fireEvent(screen.getByLabelText('Assistant command line'), 'submitEditing')
  await screen.findByText('You have a few devices.')

  fireEvent.press(await screen.findByLabelText('Task succeeded: Maybe'))
  expect(recordedTurns()[0].verdict).toBe('maybe')
})

test('clearing the recording removes its turns and their rating controls', async () => {
  window.localStorage.setItem('spr-assistant/debug-recording-v1', 'on')
  await renderReady()
  await ask('What devices do I have?')
  await screen.findByText('Did this task succeed?')

  fireEvent.press(screen.getByRole('button', { name: 'Settings' }))
  fireEvent.press(screen.getByText('Clear recording'))

  await waitFor(() =>
    expect(screen.queryByText('Did this task succeed?')).toBeNull()
  )
  expect(recordedTurns()).toEqual([])
  expect(screen.getByText('Recording (0)')).toBeTruthy()
})
