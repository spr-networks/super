import React from 'react'
import { render, screen, waitFor } from 'test-utils'
import { fireEvent } from '@testing-library/react-native'

import OTPValidate from 'components/Auth/OTPValidate'
import { api, authAPI } from 'api'
import { validatePasskey } from 'api/Passkey'

jest.mock('api/Passkey', () => ({
  isPasskeySupported: () => true,
  validatePasskey: jest.fn()
}))

const passkeyStatus = (credentials) =>
  jest
    .spyOn(api, 'get')
    .mockImplementation((url) =>
      url == '/webauthn/status'
        ? Promise.resolve({ Credentials: credentials })
        : Promise.reject({ message: 'unexpected ' + url })
    )

beforeEach(() => {
  jest.spyOn(authAPI, 'statusOTP').mockResolvedValue({ State: 'registered' })
})

afterEach(() => {
  jest.restoreAllMocks()
  validatePasskey.mockReset()
})

describe('OTP prompt passkey option', () => {
  test('is hidden when only synced passkeys are registered', async () => {
    const get = passkeyStatus([{ ID: 'a', Name: 'phone', Attested: false }])

    render(<OTPValidate onSuccess={() => {}} />)

    await waitFor(() => expect(get).toHaveBeenCalledWith('/webauthn/status'))
    await waitFor(() =>
      expect(screen.queryByText('Use Passkey Instead')).toBeNull()
    )
  })

  test('is shown when a hardware-backed passkey is registered', async () => {
    passkeyStatus([
      { ID: 'a', Name: 'phone', Attested: false },
      { ID: 'b', Name: 'yubikey', Attested: true }
    ])

    render(<OTPValidate onSuccess={() => {}} />)

    expect(await screen.findByText('Use Passkey Instead')).toBeTruthy()
  })

  test('on the login prompt explains when no hardware-backed passkey exists', async () => {
    const get = jest.spyOn(api, 'get')
    validatePasskey.mockRejectedValue({
      status: 400,
      response: {
        text: () => Promise.resolve('no hardware-backed passkeys registered\n')
      }
    })

    render(<OTPValidate isLogin={true} onSuccess={() => {}} />)

    fireEvent.press(await screen.findByText('Use Passkey Instead'))

    expect(
      await screen.findByText(
        'No hardware-backed passkey registered. Synced passkeys can only be used to log in.'
      )
    ).toBeTruthy()
    expect(get).not.toHaveBeenCalledWith('/webauthn/status')
  })
})
