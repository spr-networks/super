import React from 'react'
import { render, screen, waitFor } from 'test-utils'
import { fireEvent } from '@testing-library/react-native'

import { AlertContext } from 'AppContext'
import AddForward from 'components/Firewall/AddForward'
import { firewallAPI } from 'api'

const rule = (overrides) => ({
  Protocol: 'tcp',
  SrcIP: '0.0.0.0/0',
  SrcPort: '4444',
  DstIP: '192.168.2.118',
  DstPort: 'any',
  Description: '',
  ...overrides
})

const renderForward = (item) => {
  const alert = { error: jest.fn(), success: jest.fn() }
  render(
    <AlertContext.Provider value={alert}>
      <AddForward item={item} notifyChange={() => {}} />
    </AlertContext.Provider>
  )
  return alert
}

beforeEach(() => {
  jest.spyOn(firewallAPI, 'deleteForward').mockResolvedValue(true)
  jest.spyOn(firewallAPI, 'addForward').mockResolvedValue(true)
})

afterEach(() => jest.restoreAllMocks())

describe('port forward device port', () => {
  test('a blank device port keeps the incoming port', async () => {
    renderForward(rule())

    fireEvent.press(screen.getByText('Save'))

    await waitFor(() =>
      expect(firewallAPI.addForward).toHaveBeenCalledWith(
        expect.objectContaining({ SrcPort: '4444', DstPort: '4444' })
      )
    )
  })

  test('blank incoming and device ports forward every port', async () => {
    renderForward(rule({ SrcPort: 'any' }))
    fireEvent.changeText(screen.getByDisplayValue('any'), '')

    fireEvent.press(screen.getByText('Save'))

    await waitFor(() =>
      expect(firewallAPI.addForward).toHaveBeenCalledWith(
        expect.objectContaining({ SrcPort: 'any', DstPort: 'any' })
      )
    )
  })

  test('a port range needs a device port', () => {
    const alert = renderForward(rule({ SrcPort: '1000-2000' }))

    fireEvent.press(screen.getByText('Save'))

    expect(alert.error).toHaveBeenCalledWith(
      'Device port required',
      'Enter a device port to forward a port range'
    )
    expect(firewallAPI.deleteForward).not.toHaveBeenCalled()
    expect(firewallAPI.addForward).not.toHaveBeenCalled()
  })

  test('an explicit device port is kept', async () => {
    renderForward(rule({ DstPort: '8080' }))

    fireEvent.press(screen.getByText('Save'))

    await waitFor(() =>
      expect(firewallAPI.addForward).toHaveBeenCalledWith(
        expect.objectContaining({ SrcPort: '4444', DstPort: '8080' })
      )
    )
  })
})
