import React from 'react'
import { TextInput } from 'react-native'
import { fireEvent, render, screen } from 'test-utils'

import TerminalPane from 'components/Assistant/TerminalPane'

const domTarget = (matches) => ({ closest: (selector) => (matches(selector) ? {} : null) })

const renderTerminal = () =>
  render(
    <TerminalPane
      messages={[]}
      banner="Type a command"
      onSubmit={jest.fn()}
    />
  )

beforeEach(() => {
  TextInput.prototype.focus.mockClear()
})

test('pressing the terminal focuses the command line', () => {
  renderTerminal()

  fireEvent.press(screen.getByText('Type a command'), {
    target: domTarget(() => false)
  })

  expect(TextInput.prototype.focus).toHaveBeenCalledTimes(1)
})

test('pressing a text field inside the terminal keeps focus in that field', () => {
  renderTerminal()

  fireEvent.press(screen.getByText('Type a command'), {
    target: domTarget((selector) => selector.includes('textarea'))
  })

  expect(TextInput.prototype.focus).not.toHaveBeenCalled()
})
