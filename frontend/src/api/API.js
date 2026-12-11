import createServer, { shutdownMockAPI } from 'api/MockAPI'
import { Base64 } from 'utils'
import { Platform } from 'react-native'
import AsyncStorage from '@react-native-async-storage/async-storage'

let gApiURL = null

const activeRouteGuards = new Set()
export const withApiRouteGuard = async (expectedURL, callback) => {
  const guard = { expectedURL }
  activeRouteGuards.add(guard)
  try { return await callback() } finally { activeRouteGuards.delete(guard) }
}
const assertReviewedRouter = () => {
  for (const { expectedURL } of activeRouteGuards) {
    if (getApiURL() !== expectedURL) throw new Error('The selected router changed during the reviewed operation. Refresh state before continuing.')
  }
}

//TODO add unregister handlers. support only one for now
const gErrorHandlers = {}
export const registerErrorHandler = (status, fn) => {
  gErrorHandlers[status] = [fn]
}

export const setApiURL = (url) => {
  if (url == 'mock') {
    gApiURL = url
    createServer()
    return
  }

  // Leaving mock mode: stop MirageJS from intercepting requests to the
  // real backend (it patches global fetch/XHR until shut down).
  shutdownMockAPI()

  if (!url.endsWith('/')) {
    url += '/'
  }

  gApiURL = url
}

export const isMockAPI = () => {
  const { REACT_APP_API } = process.env
  return REACT_APP_API == 'mock' || gApiURL == 'mock'
}

export const getApiURL = () => {
  /*if (gApiURL !== null) {
    return gApiURL
  }*/

  const { REACT_APP_API } = process.env

  if (REACT_APP_API == 'mock' || gApiURL == 'mock') {
    createServer()
    return '/'
  }

  if (Platform.OS == 'ios' || Platform.OS == 'macos' || Platform.OS == 'android') {
    return gApiURL || 'http://192.168.2.1/'
  }

  if (REACT_APP_API) {
    if (Platform.OS == 'web' && process.env.NODE_ENV == 'development') {
      return document.location.origin + '/__spr_api/'
    }
    try {
      let url = new URL(REACT_APP_API)
      return url.toString()
    } catch (e) {
      throw e
    }
  }

  return document.location.origin + '/'
}

export const getWsURL = () => {
  let url = getApiURL()
  if (url.startsWith('https://')) {
    return url.replace('https://', 'wss://') + 'ws'
  } else {
    return url.replace('http://', 'ws://') + 'ws'
  }
}

export const getApiHostname = () => {
  return getApiURL()
    .replace(/^https?:\/\//, '')
    .replace(/\/.*/, '')
}

let gAuthHeaders = null

let gReadCache = null
export const setApiReadCache = (enabled) => {
  gReadCache = enabled ? new Map() : null
}
let gRequestObserver = null
export const setApiRequestObserver = (fn) => {
  gRequestObserver = typeof fn === 'function' ? fn : null
}
let gResponseRecorder = null
export const setApiResponseRecorder = (fn) => {
  gResponseRecorder = typeof fn === 'function' ? fn : null
}
//tbd need to sync to mesh
let gJWTOTPHeader = null

export const setAuthReturn = (url) => {
  AsyncStorage.setItem(
    'auth-return',
    JSON.stringify({
      url: url
    })
  )
}

export const getAuthReturn = () => {
  return AsyncStorage.getItem('auth-return').then((good) => {
    let x = JSON.parse(good)
    return x.url ? x.url : '/admin/home'
  })
}

export const getJWTOTPHeader = () => gJWTOTPHeader

export const setJWTOTPHeader = (jwt = '') => {
  if (gJWTOTPHeader != jwt) {
    AsyncStorage.setItem(
      'jwt-otp',
      JSON.stringify({
        jwt: jwt
      })
    )
    gJWTOTPHeader = jwt
  }
  return gJWTOTPHeader
}

//request helper
class API {
  baseURL = ''
  authHeaders = ''
  remoteURL = ''

  getApiURL() {
    if (this.remoteURL != '') {
      return this.remoteURL
    }
    return getApiURL()
  }

  constructor(baseURL = '') {
    this.baseURL = baseURL.replace(/^\/+/, '')
    this.getAuthHeaders()
  }

  registerErrorHandler(status, callback) {
    registerErrorHandler(status, callback)
  }

  // reads from Async/localStorage if no username provided
  async getAuthHeaders(username = null, password = null) {
    let otp = await AsyncStorage.getItem('jwt-otp')
    let jwt = JSON.parse(otp)
    if (jwt && jwt.jwt) {
      setJWTOTPHeader(jwt.jwt)
    }

    if (username && password) {
      return 'Basic ' + Base64.btoa(username + ':' + password)
    }

    if (gAuthHeaders) {
      return gAuthHeaders
    }

    let login = await AsyncStorage.getItem('user')
    let user = JSON.parse(login)
    if (user && user.token) {
      gAuthHeaders = 'Bearer ' + user.token
    } else if (user && user.authdata) {
      gAuthHeaders = 'Basic ' + user.authdata
    }

    return gAuthHeaders
  }

  setAuthHeaders(username = '', password = '') {
    this.authHeaders = 'Basic ' + Base64.btoa(username + ':' + password)
    gAuthHeaders = this.authHeaders
  }

  setAuthTokenHeaders(token = '') {
    this.authHeaders = 'Bearer ' + token
  }

  setRemoteURL(url) {
    this.remoteURL = url
  }

  async fetch(method = 'GET', url, body) {
    assertReviewedRouter()
    if (url == undefined) {
      url = method
      method = 'GET'
    }

    //instances cache authHeaders; re-sync from the login credentials so a
    //re-login, logout or router switch does not replay stale credentials
    if (this.remoteURL == '') {
      this.authHeaders = gAuthHeaders
    }

    if (!this.authHeaders) {
      this.authHeaders = await this.getAuthHeaders()
    }

    let headers = {
      'X-Requested-With': 'react',
      'Content-Type': 'application/json'
    }

    if (this.authHeaders) {
      headers.Authorization = this.authHeaders
    }

    if (gJWTOTPHeader && this.remoteURL == '') {
      headers['X-JWT-OTP'] = gJWTOTPHeader
    }

    let opts = {
      method,
      headers
    }

    if (body !== undefined && body !== null) {
      opts.body = JSON.stringify(body)
    }

    assertReviewedRouter()
    let baseURL = this.getApiURL() + this.baseURL
    // get rid of //
    if (url[0] == '/' && baseURL.length && baseURL[baseURL.length - 1] == '/') {
      url = url.substr(1)
    }

    let _url = `${baseURL}${url}`
    const cache = gReadCache
    if (cache && method !== 'GET') cache.clear()
    if (cache && method === 'GET') {
      const key = `${headers.Authorization || ''}\n${_url}`
      if (!cache.has(key)) {
        const pending = this.fetchObserved(method, _url, url, opts)
        cache.set(key, pending)
        pending.then((r) => { if (!r.ok) cache.delete(key) }, () => cache.delete(key))
      }
      return cache.get(key).then((response) => response.clone())
    }
    return this.fetchObserved(method, _url, url, opts)
  }

  fetchObserved(method, _url, url, opts) {
    const observer = gRequestObserver
    const recorder = gResponseRecorder
    if (!observer && !recorder) return fetch(_url, opts)
    const started = Date.now()
    const path = `${this.baseURL}${url}`.replace(/\/\/+/g, '/').split('?')[0]
    const report = (extra, response) => {
      try {
        if (observer) observer({ method, path, ms: Date.now() - started, ...extra })
      } catch (e) {}
      try {
        if (recorder) recorder({ method, url: _url, base: this.getApiURL(), body: opts.body, response, ...extra })
      } catch (e) {}
    }
    return fetch(_url, opts).then(
      (response) => {
        report({ status: response.status }, recorder ? response.clone() : undefined)
        return response
      },
      (error) => {
        report({ error: error?.message || String(error) })
        throw error
      }
    )
  }

  async request(method = 'GET', url, body) {
    // if forced to not return data
    let skipReturnValue = method == 'DELETE'

    return this.fetch(method, url, body)
      .then((response) => {

        if (response.redirected) {
          const url = new URL(response.url);
          if (url.pathname === '/auth/validate' || url.pathname === '/auth/validate/') {
            if (Platform.OS == 'web') {
              window.location.href = '/auth/validate';
            } else {
              //native has no page navigation; surface as 401 so the OTP
              //modal handler runs instead of json-parsing the redirect html
              return Promise.reject({
                message: 'OTP required',
                status: 401,
                response
              })
            }
          }
        }

        if (!response.ok) {
          return Promise.reject({
            message: response.status,
            status: response.status,
            response
          })
        }

        const contentType = response.headers.get('Content-Type')
        if (!contentType || skipReturnValue) {
          return Promise.resolve(true)
        }

        // weird behaviour from react-native
        if (contentType.includes('text/html')) {
          return response.json()
        }

        if (contentType.includes('application/json')) {
          return response.json()
        } else if (contentType.includes('text/plain')) {
          return response.text()
        } else if (contentType.includes('application/x-x509-ca-cert')) {
          return response.text()
        } else if (
          contentType.startsWith('application/x-gtar-compressed') ||
          contentType.includes('gzip')
        ) {
          return response.blob()
        }

        return Promise.reject({ message: 'unknown Content-Type' })
      })
      .catch((err) => {
        //call registered handlers
        //console.log('-- Throoow', err)
        let status = parseInt(err.status)
        if (Array.isArray(gErrorHandlers[status])) {
          gErrorHandlers[status].map((handler) => {
            handler(err)
          })
        }

        return Promise.reject(err)
      })
  }

  get(url) {
    return this.request('GET', url)
  }

  put(url, data) {
    return this.request('PUT', url, data)
  }

  delete(url, data) {
    return this.request('DELETE', url, data)
  }

  features(url) {
    return this.get('/features')
  }

  //plugins = array or string
  version(plugins = null) {
    let params = new URLSearchParams()

    if (plugins?.length) {
      if (!Array.isArray(plugins)) {
        plugins = ['' + plugins]
      }

      plugins.map((p) => params.append('plugin', p))
    }

    return this.get(`/version?${params}`)
  }

  // auto-check-update status
  getCheckUpdates() {
    return this.get('/checkupdates')
  }

  setCheckUpdates() {
    return this.put('/checkupdates')
  }

  clearCheckUpdates() {
    return this.delete('/checkupdates')
  }

  restart() {
    return this.put('/restart')
  }
}

export default API
export const api = new API()

export const testLogin = (username, password, callback) => {
  api.setAuthHeaders(username, password)
  api
    .get('/status?json=' + Math.random())
    .then((data) => {
      return callback(data == 'Online')
    })
    .catch((error) => {
      callback(false, error)
    })
}

export const clearLogin = () => {
  gAuthHeaders = null
  setJWTOTPHeader('')
  return AsyncStorage.removeItem('user')
}

export const saveTokenLogin = (
  username,
  token,
  hostname = null,
  protocol = null
) => {
  gAuthHeaders = 'Bearer ' + token
  setJWTOTPHeader('')
  return AsyncStorage.setItem(
    'user',
    JSON.stringify({ token, username, hostname, protocol })
  )
}

export const saveLogin = (
  username,
  password,
  hostname = null,
  protocol = null,
  secure = false
) => {
  gAuthHeaders = 'Basic ' + Base64.btoa(username + ':' + password)

  //an OTP JWT from a previous login/router is invalid for this one
  setJWTOTPHeader('')

  let authdata = Base64.btoa(username + ':' + password)

  let user = { username, hostname, protocol, secure }
  if (!secure) Object.assign(user, { authdata, password })

  return AsyncStorage.setItem('user', JSON.stringify(user))
}
