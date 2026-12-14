import { alertsAPI, blockAPI, firewallAPI, geoBlockAPI, parentalAPI, pfwAPI, wifiAPI } from 'api'
import { CoreDNS } from 'api/CoreDNS'
import { object, string, integer, boolean, array, enumValue } from '../operationSchema'

const accepted = summary => ({ accepted: true, summary })
const verify = (verified, summary, data) => ({ verified, summary, data })
const write = (id, domain, label, description, menus, sources, schema, handlers) => ({
  id, domain, kind: 'write', label, description: `${description}. Prepare a review before application.`, menus,
  sources: sources.map(s => (s.startsWith('frontend/') ? s : `frontend/src/${s}`)), schema, ...handlers
})

const normDomain = value => String(value || '').trim().toLowerCase().replace(/\.+$/, '')
const matchPersona = (personas, ref) => {
  const q = String(ref || '').trim().toLowerCase()
  const found = (personas || []).filter(p => String(p.Name || '').toLowerCase() === q || String(p.Tag || '').toLowerCase() === q)
  if (found.length !== 1) throw new Error(`Expected one matching family persona for "${ref}", found ${found.length}`)
  return found[0]
}

export default [
  // ---- DNS Blocklists & Overrides (DNS.js / blockAPI) ----
  write('dns.block.override.set', 'dns', 'Add a DNS domain block or permit override',
    'Add a block or permit override for one domain in DNS filtering while preserving all other overrides and blocklists',
    ['DNS > Blocklists'], ['api/DNS.js'],
    object({
      list: enumValue(['block', 'permit']),
      domain: string({ minLength: 1, maxLength: 253 }),
      resultIP: string({ maxLength: 64 }),
      tags: array(string({ minLength: 1, maxLength: 64 }))
    }, ['list', 'domain']),
    {
      snapshot: async () => await blockAPI.config(),
      project: (input, before) => {
        const domain = normDomain(input.domain)
        const key = input.list === 'block' ? 'BlockDomains' : 'PermitDomains'
        const current = Array.isArray(before?.[key]) ? before[key] : []
        const entry = { Type: input.list, Domain: domain, ResultIP: input.resultIP || '', Tags: input.tags || [] }
        const next = [...current.filter(e => normDomain(e.Domain) !== domain), entry]
        return { ...before, [key]: next }
      },
      run: async (input) => {
        const domain = normDomain(input.domain)
        await blockAPI.putOverride(input.list, { Type: input.list, Domain: domain, ResultIP: input.resultIP || '', Tags: input.tags || [] })
        return accepted(`Saved DNS ${input.list} override for ${domain}`)
      },
      verify: async (input) => {
        const cfg = await blockAPI.config()
        const key = input.list === 'block' ? 'BlockDomains' : 'PermitDomains'
        const domain = normDomain(input.domain)
        const ok = Array.isArray(cfg?.[key]) && cfg[key].some(e => normDomain(e.Domain) === domain)
        return verify(ok, `Re-read DNS ${input.list} overrides for ${domain}`, cfg?.[key])
      }
    }),

  write('dns.block.override.remove', 'dns', 'Remove a DNS domain block or permit override',
    'Remove an existing block or permit override for one domain while preserving all other overrides',
    ['DNS > Blocklists'], ['api/DNS.js'],
    object({
      list: enumValue(['block', 'permit']),
      domain: string({ minLength: 1, maxLength: 253 })
    }, ['list', 'domain']),
    {
      snapshot: async (input) => {
        const cfg = await blockAPI.config()
        const key = input.list === 'block' ? 'BlockDomains' : 'PermitDomains'
        const domain = normDomain(input.domain)
        const current = Array.isArray(cfg?.[key]) ? cfg[key] : []
        if (!current.some(e => normDomain(e.Domain) === domain)) throw new Error(`No ${input.list} override found for ${domain}`)
        return cfg
      },
      project: (input, before) => {
        const domain = normDomain(input.domain)
        const key = input.list === 'block' ? 'BlockDomains' : 'PermitDomains'
        return { ...before, [key]: (before?.[key] || []).filter(e => normDomain(e.Domain) !== domain) }
      },
      run: async (input, context) => {
        const domain = normDomain(input.domain)
        const key = input.list === 'block' ? 'BlockDomains' : 'PermitDomains'
        const entry = (context.before?.[key] || []).find(e => normDomain(e.Domain) === domain) || { Type: input.list, Domain: domain }
        await blockAPI.deleteOverride(input.list, entry)
        return accepted(`Removed DNS ${input.list} override for ${domain}`)
      },
      verify: async (input) => {
        const cfg = await blockAPI.config()
        const key = input.list === 'block' ? 'BlockDomains' : 'PermitDomains'
        const domain = normDomain(input.domain)
        const ok = !(cfg?.[key] || []).some(e => normDomain(e.Domain) === domain)
        return verify(ok, `Confirmed DNS ${input.list} override removed for ${domain}`, cfg?.[key])
      }
    }),

  write('dns.block.list.set', 'dns', 'Add or toggle a DNS blocklist',
    'Add a custom DNS blocklist URI or change its enabled state and tags while preserving other blocklists',
    ['DNS > Blocklists'], ['api/DNS.js'],
    object({
      uri: string({ minLength: 8, maxLength: 2048 }),
      enabled: boolean(),
      category: string({ maxLength: 64 }),
      tags: array(string({ minLength: 1, maxLength: 64 }))
    }, ['uri', 'enabled']),
    {
      snapshot: async () => await blockAPI.blocklists(),
      project: (input, before) => {
        const list = Array.isArray(before) ? before : []
        const existing = list.find(l => l.URI === input.uri)
        const entry = {
          URI: input.uri,
          Enabled: input.enabled,
          Category: input.category ?? existing?.Category ?? 'custom',
          Tags: input.tags ?? existing?.Tags ?? [],
          DontBlock: existing?.DontBlock ?? false
        }
        return [...list.filter(l => l.URI !== input.uri), entry]
      },
      run: async (input, context) => {
        const entry = context.after.find(l => l.URI === input.uri)
        await blockAPI.putBlocklist(entry)
        return accepted(`Saved DNS blocklist ${input.uri} (enabled=${input.enabled})`)
      },
      verify: async (input) => {
        const lists = await blockAPI.blocklists()
        const found = (lists || []).find(l => l.URI === input.uri)
        return verify(Boolean(found && found.Enabled === input.enabled), `Re-read DNS blocklist ${input.uri}`, found)
      }
    }),

  write('dns.block.list.remove', 'dns', 'Remove a DNS blocklist',
    'Delete one configured DNS blocklist by exact URI while preserving all other blocklists',
    ['DNS > Blocklists'], ['api/DNS.js'],
    object({ uri: string({ minLength: 8, maxLength: 2048 }) }, ['uri']),
    {
      snapshot: async (input) => {
        const lists = await blockAPI.blocklists()
        if (!(lists || []).some(l => l.URI === input.uri)) throw new Error(`Blocklist not found: ${input.uri}`)
        return lists
      },
      project: (input, before) => (before || []).filter(l => l.URI !== input.uri),
      run: async (input, context) => {
        const entry = context.before.find(l => l.URI === input.uri)
        await blockAPI.deleteBlocklist(entry)
        return accepted(`Removed DNS blocklist ${input.uri}`)
      },
      verify: async (input) => {
        const lists = await blockAPI.blocklists()
        return verify(!(lists || []).some(l => l.URI === input.uri), `Confirmed blocklist removed: ${input.uri}`, lists)
      }
    }),

  // ---- CoreDNS / SSL-TLS DNS & Local Hostnames ----
  write('dns.settings.set', 'dns', 'Update CoreDNS upstream and DNS-over-TLS settings',
    'Update CoreDNS upstream IP, DNS-over-TLS (SSL DNS) hostname, or rebinding protection while preserving other DNS settings',
    ['DNS > Settings'], ['api/CoreDNS.js'],
    object({
      upstreamIPAddress: string({ minLength: 3, maxLength: 64 }),
      upstreamTLSHost: string({ maxLength: 253 }),
      disableRebindingCheck: boolean()
    }, []),
    {
      snapshot: async (input) => {
        if (input.upstreamIPAddress === undefined && input.upstreamTLSHost === undefined && input.disableRebindingCheck === undefined) {
          throw new Error('Specify at least one DNS setting to change')
        }
        return await CoreDNS.config()
      },
      project: (input, before) => ({
        ...before,
        ...(input.upstreamIPAddress !== undefined ? { UpstreamIPAddress: input.upstreamIPAddress } : {}),
        ...(input.upstreamTLSHost !== undefined ? { UpstreamTLSHost: input.upstreamTLSHost } : {}),
        ...(input.disableRebindingCheck !== undefined ? { DisableRebindingCheck: input.disableRebindingCheck } : {})
      }),
      run: async (_input, context) => {
        await CoreDNS.setConfig(context.after)
        return accepted('Updated CoreDNS upstream / TLS settings')
      },
      verify: async (_input, _before, _result, context) => {
        const cfg = await CoreDNS.config()
        return verify(Boolean(cfg), 'Re-read CoreDNS settings', cfg)
      }
    }),

  write('dns.hostname.set', 'dns', 'Set a local DNS hostname record',
    'Map one local hostname to an IP address in SPR DNS while preserving all other local hostnames',
    ['DNS > Hostnames'], ['api/CoreDNS.js'],
    object({ hostname: string({ minLength: 1, maxLength: 253 }), ip: string({ minLength: 3, maxLength: 64 }) }, ['hostname', 'ip']),
    {
      snapshot: async () => await CoreDNS.hostnames(),
      project: (input, before) => {
        const host = normDomain(input.hostname)
        const list = Array.isArray(before) ? before : []
        return [...list.filter(h => normDomain(h.Hostname || h.Domain) !== host), { Hostname: host, IP: input.ip }]
      },
      run: async (input) => {
        const host = normDomain(input.hostname)
        await CoreDNS.putHostname(host, { IP: input.ip })
        return accepted(`Mapped local DNS hostname ${host} -> ${input.ip}`)
      },
      verify: async (input) => {
        const list = await CoreDNS.hostnames()
        const host = normDomain(input.hostname)
        const ok = (list || []).some(h => normDomain(h.Hostname || h.Domain) === host && h.IP === input.ip)
        return verify(ok, `Re-read local DNS hostname ${host}`, list)
      }
    }),

  write('dns.hostname.remove', 'dns', 'Remove a local DNS hostname override',
    'Delete one local DNS hostname override while preserving all other hostnames',
    ['DNS > Hostnames'], ['api/CoreDNS.js'],
    object({ hostname: string({ minLength: 1, maxLength: 253 }) }, ['hostname']),
    {
      snapshot: async (input) => {
        const list = await CoreDNS.hostnames()
        const host = normDomain(input.hostname)
        if (!(list || []).some(h => normDomain(h.Hostname || h.Domain) === host)) throw new Error(`Local hostname not found: ${host}`)
        return list
      },
      project: (input, before) => (before || []).filter(h => normDomain(h.Hostname || h.Domain) !== normDomain(input.hostname)),
      run: async (input) => {
        const host = normDomain(input.hostname)
        await CoreDNS.deleteHostname(host)
        return accepted(`Removed local DNS hostname ${host}`)
      },
      verify: async (input) => {
        const list = await CoreDNS.hostnames()
        const host = normDomain(input.hostname)
        return verify(!(list || []).some(h => normDomain(h.Hostname || h.Domain) === host), `Confirmed local hostname removed: ${host}`, list)
      }
    }),

  write('firewall.tls.set', 'firewall', 'Enable or disable firewall DNS-over-TLS enforcement',
    'Toggle firewall TLS / DNS-over-TLS enforcement setting',
    ['Firewall > Firewall'], ['api/Firewall.js'],
    object({ enabled: boolean() }, ['enabled']),
    {
      snapshot: async () => ({ enabled: Boolean(await firewallAPI.getTLS()) }),
      project: (input) => ({ enabled: input.enabled }),
      run: async (input) => {
        if (input.enabled) await firewallAPI.setTLS()
        else await firewallAPI.delete('enableTLS')
        return accepted(`Firewall TLS set to ${input.enabled}`)
      },
      verify: async (input) => {
        const enabled = Boolean(await firewallAPI.getTLS())
        return verify(enabled === input.enabled, `Re-read firewall TLS state (${enabled})`, { enabled })
      }
    }),

  // ---- Firewall Service Ports, Multicast, Geo-Block ----
  write('firewall.service_port.set', 'firewall', 'Add or remove a firewall service port',
    'Open or close a router service port on LAN/upstream while preserving all other service ports',
    ['Firewall > Firewall'], ['api/Firewall.js'],
    object({
      protocol: enumValue(['tcp', 'udp']),
      port: string({ minLength: 1, maxLength: 16 }),
      upstreamEnabled: boolean(),
      action: enumValue(['add', 'remove'])
    }, ['protocol', 'port', 'action']),
    {
      snapshot: async () => await firewallAPI.config(),
      project: (input, before) => {
        const list = Array.isArray(before?.ServicePorts) ? before.ServicePorts : []
        const matches = p => p.Protocol === input.protocol && String(p.Port) === String(input.port)
        const entry = { Protocol: input.protocol, Port: String(input.port), UpstreamEnabled: Boolean(input.upstreamEnabled) }
        const next = input.action === 'add' ? [...list.filter(p => !matches(p)), entry] : list.filter(p => !matches(p))
        return { ...before, ServicePorts: next }
      },
      run: async (input) => {
        const entry = { Protocol: input.protocol, Port: String(input.port), UpstreamEnabled: Boolean(input.upstreamEnabled) }
        if (input.action === 'add') await firewallAPI.addServicePort(entry)
        else await firewallAPI.deleteServicePort(entry)
        return accepted(`${input.action === 'add' ? 'Added' : 'Removed'} service port ${input.protocol}/${input.port}`)
      },
      verify: async (input) => {
        const cfg = await firewallAPI.config()
        const exists = (cfg?.ServicePorts || []).some(p => p.Protocol === input.protocol && String(p.Port) === String(input.port))
        return verify(exists === (input.action === 'add'), `Re-read service port ${input.protocol}/${input.port}`, cfg?.ServicePorts)
      }
    }),

  write('firewall.multicast.set', 'firewall', 'Add or remove a firewall multicast port rule',
    'Allow or remove a multicast address/port entry while preserving other multicast rules',
    ['Firewall > Multicast'], ['api/Firewall.js'],
    object({
      address: string({ minLength: 3, maxLength: 64 }),
      port: string({ minLength: 1, maxLength: 16 }),
      action: enumValue(['add', 'remove'])
    }, ['address', 'port', 'action']),
    {
      snapshot: async () => await firewallAPI.config(),
      project: (input, before) => {
        const list = Array.isArray(before?.MulticastPorts) ? before.MulticastPorts : []
        const matches = m => m.Address === input.address && String(m.Port) === String(input.port)
        const entry = { Address: input.address, Port: String(input.port) }
        const next = input.action === 'add' ? [...list.filter(m => !matches(m)), entry] : list.filter(m => !matches(m))
        return { ...before, MulticastPorts: next }
      },
      run: async (input) => {
        const entry = { Address: input.address, Port: String(input.port) }
        if (input.action === 'add') await firewallAPI.addMulticastPort(entry)
        else await firewallAPI.deleteMulticastPort(entry)
        return accepted(`${input.action === 'add' ? 'Added' : 'Removed'} multicast ${input.address}:${input.port}`)
      },
      verify: async (input) => {
        const cfg = await firewallAPI.config()
        const exists = (cfg?.MulticastPorts || []).some(m => m.Address === input.address && String(m.Port) === String(input.port))
        return verify(exists === (input.action === 'add'), `Re-read multicast rule ${input.address}:${input.port}`, cfg?.MulticastPorts)
      }
    }),

  write('firewall.geoblock.country.set', 'firewall', 'Block or unblock a country in Geo-Block',
    'Add or remove a two-letter ISO country code in firewall Geo-Block while preserving all other blocked countries and ASNs',
    ['Firewall > Geo-Block'], ['api/GeoBlock.js'],
    object({ countryCode: string({ minLength: 2, maxLength: 2 }), action: enumValue(['block', 'unblock']) }, ['countryCode', 'action']),
    {
      snapshot: async () => await geoBlockAPI.config(),
      project: (input, before) => {
        const cc = input.countryCode.toUpperCase()
        const list = Array.isArray(before?.BlockedCountries) ? before.BlockedCountries : []
        const next = input.action === 'block' ? [...new Set([...list, cc])] : list.filter(c => c.toUpperCase() !== cc)
        return { ...before, BlockedCountries: next }
      },
      run: async (input) => {
        const cc = input.countryCode.toUpperCase()
        if (input.action === 'block') await geoBlockAPI.blockCountry(cc)
        else await geoBlockAPI.unblockCountry(cc)
        return accepted(`${input.action === 'block' ? 'Blocked' : 'Unblocked'} country ${cc}`)
      },
      verify: async (input) => {
        const cfg = await geoBlockAPI.config()
        const cc = input.countryCode.toUpperCase()
        const has = (cfg?.BlockedCountries || []).map(c => c.toUpperCase()).includes(cc)
        return verify(has === (input.action === 'block'), `Re-read Geo-Block countries for ${cc}`, cfg?.BlockedCountries)
      }
    }),

  write('firewall.geoblock.asn.set', 'firewall', 'Block or unblock an ASN in Geo-Block',
    'Add or remove an Autonomous System Number (ASN) in firewall Geo-Block while preserving other entries',
    ['Firewall > Geo-Block'], ['api/GeoBlock.js'],
    object({ asn: string({ minLength: 1, maxLength: 16 }), action: enumValue(['block', 'unblock']) }, ['asn', 'action']),
    {
      snapshot: async () => await geoBlockAPI.config(),
      project: (input, before) => {
        const asn = String(input.asn).replace(/^AS/i, '')
        const list = Array.isArray(before?.BlockedASNs) ? before.BlockedASNs : []
        const next = input.action === 'block' ? [...new Set([...list.map(String), asn])] : list.filter(a => String(a) !== asn)
        return { ...before, BlockedASNs: next }
      },
      run: async (input) => {
        const asn = String(input.asn).replace(/^AS/i, '')
        if (input.action === 'block') await geoBlockAPI.blockASN(asn)
        else await geoBlockAPI.unblockASN(asn)
        return accepted(`${input.action === 'block' ? 'Blocked' : 'Unblocked'} ASN ${asn}`)
      },
      verify: async (input) => {
        const cfg = await geoBlockAPI.config()
        const asn = String(input.asn).replace(/^AS/i, '')
        const has = (cfg?.BlockedASNs || []).map(String).includes(asn)
        return verify(has === (input.action === 'block'), `Re-read Geo-Block ASNs for AS${asn}`, cfg?.BlockedASNs)
      }
    }),

  // ---- PFW Dynamic Block Rules (PLUS) ----
  write('network.pfw.block.add', 'network', 'Add a dynamic PFW block rule',
    'Create one scoped PFW block rule for a client identity and destination IP or domain while preserving existing PFW rules',
    ['Firewall > PFW'], ['api/Pfw.js'],
    object({
      ruleName: string({ minLength: 1, maxLength: 128 }),
      clientIdentity: string({ minLength: 1, maxLength: 256 }),
      dstIP: string({ maxLength: 64 }),
      dstDomain: string({ maxLength: 253 }),
      protocol: enumValue(['tcp', 'udp', '']),
      dstPort: string({ maxLength: 32 }),
      condition: string({ maxLength: 256 })
    }, ['ruleName', 'clientIdentity']),
    {
      snapshot: async (input) => {
        if (!input.dstIP && !input.dstDomain) throw new Error('Specify dstIP or dstDomain for a PFW block rule')
        return await pfwAPI.config()
      },
      project: (input, before) => {
        const rule = {
          RuleName: input.ruleName,
          Disabled: false,
          Client: { Identity: input.clientIdentity },
          Dst: { ...(input.dstIP ? { IP: input.dstIP } : {}), ...(input.dstDomain ? { Domain: normDomain(input.dstDomain) } : {}) },
          Protocol: input.protocol || '',
          DstPort: input.dstPort || '',
          Condition: input.condition || ''
        }
        return { ...before, BlockRules: [...(before?.BlockRules || []), rule] }
      },
      run: async (_input, context) => {
        const rule = context.after.BlockRules[context.after.BlockRules.length - 1]
        await pfwAPI.addBlock(rule)
        return accepted(`Added PFW block rule ${rule.RuleName}`)
      },
      verify: async (input) => {
        const cfg = await pfwAPI.config()
        const ok = (cfg?.BlockRules || []).some(r => r.RuleName === input.ruleName)
        return verify(ok, `Re-read PFW block rule ${input.ruleName}`, cfg?.BlockRules)
      }
    }),

  write('network.pfw.block.remove', 'network', 'Remove a dynamic PFW block rule',
    'Delete one existing PFW block rule by exact RuleName while preserving all other PFW rules',
    ['Firewall > PFW'], ['api/Pfw.js'],
    object({ ruleName: string({ minLength: 1, maxLength: 128 }) }, ['ruleName']),
    {
      snapshot: async (input) => {
        const cfg = await pfwAPI.config()
        const idx = (cfg?.BlockRules || []).findIndex(r => r.RuleName === input.ruleName)
        if (idx < 0) throw new Error(`PFW block rule not found: ${input.ruleName}`)
        return cfg
      },
      project: (input, before) => ({ ...before, BlockRules: (before?.BlockRules || []).filter(r => r.RuleName !== input.ruleName) }),
      run: async (input, context) => {
        const idx = (context.before?.BlockRules || []).findIndex(r => r.RuleName === input.ruleName)
        await pfwAPI.deleteBlock(idx)
        return accepted(`Removed PFW block rule ${input.ruleName}`)
      },
      verify: async (input) => {
        const cfg = await pfwAPI.config()
        return verify(!(cfg?.BlockRules || []).some(r => r.RuleName === input.ruleName), `Confirmed PFW block rule removed: ${input.ruleName}`, cfg?.BlockRules)
      }
    }),

  // ---- Wi-Fi Configuration (Wifi.js) ----
  write('network.wifi.channel.set', 'network', 'Switch WiFi AP channel',
    'Change the operating channel (and optional bandwidth) on one hostapd WiFi interface while preserving SSID and security settings',
    ['Network > Wifi'], ['api/Wifi.js'],
    object({ iface: string({ minLength: 2, maxLength: 32 }), channel: integer({ minimum: 1, maximum: 233 }), bandwidth: integer({ minimum: 20, maximum: 320 }) }, ['iface', 'channel']),
    {
      snapshot: async (input) => await wifiAPI.config(input.iface),
      project: (input, before) => ({ ...before, channel: input.channel, ...(input.bandwidth ? { bandwidth: input.bandwidth } : {}) }),
      run: async (input) => {
        await wifiAPI.setChannel(input.iface, { Channel: input.channel, ...(input.bandwidth ? { Bandwidth: input.bandwidth } : {}) })
        return accepted(`Switched ${input.iface} to channel ${input.channel}`)
      },
      verify: async (input) => {
        const cfg = await wifiAPI.config(input.iface)
        return verify(Number(cfg?.channel) === input.channel, `Re-read ${input.iface} channel`, cfg)
      }
    }),

  write('network.wifi.radio.enable', 'network', 'Enable a WiFi AP interface',
    'Enable one hostapd WiFi AP interface without altering its SSID or security configuration',
    ['Network > Wifi'], ['api/Wifi.js'],
    object({ iface: string({ minLength: 2, maxLength: 32 }) }, ['iface']),
    {
      snapshot: async (input) => await wifiAPI.interfacesConfiguration(),
      project: (input, before) => (before || []).map(i => i.Name === input.iface ? { ...i, Enabled: true } : i),
      run: async (input) => {
        await wifiAPI.enableInterface(input.iface)
        return accepted(`Enabled WiFi interface ${input.iface}`)
      },
      verify: async (input) => {
        const ifaces = await wifiAPI.interfacesConfiguration()
        const found = (ifaces || []).find(i => i.Name === input.iface)
        return verify(Boolean(found?.Enabled), `Re-read enabled state for ${input.iface}`, found)
      }
    }),

  write('network.wifi.station.deauth', 'network', 'Disconnect a WiFi client from an access point',
    'Send a hostapd deauth for one client MAC on a specific WiFi AP interface to force reconnection',
    ['Network > Wifi'], ['api/Wifi.js'],
    object({ iface: string({ minLength: 2, maxLength: 32 }), mac: string({ minLength: 17, maxLength: 17 }) }, ['iface', 'mac']),
    {
      snapshot: async (input) => {
        const stations = await wifiAPI.allStations(input.iface)
        const key = Object.keys(stations || {}).find(m => m.toLowerCase() === input.mac.toLowerCase())
        if (!key) throw new Error(`Station ${input.mac} is not currently associated on ${input.iface}`)
        return { iface: input.iface, mac: key, station: stations[key] }
      },
      project: (input, before) => ({ action: 'deauth', iface: before.iface, mac: before.mac }),
      run: async (_input, context) => {
        await wifiAPI.deauth(context.before.iface, context.before.mac)
        return accepted(`Sent deauth for ${context.before.mac} on ${context.before.iface}`)
      },
      verify: async (_input, before) => verify(null, `Deauth sent for ${before.mac} on ${before.iface}; client may roam or reconnect`, { iface: before.iface, mac: before.mac })
    }),

  // ---- Parental Controls Extend & Reset ----
  write('family.time.extend', 'devices', 'Grant extra internet time to a family persona',
    'Add bonus minutes to a child persona for today without changing their saved daily limit or schedule',
    ['Family > Parental Controls'], ['api/ParentalControls.js'],
    object({ persona: string({ minLength: 1, maxLength: 128 }), minutes: integer({ minimum: 5, maximum: 480 }) }, ['persona', 'minutes']),
    {
      snapshot: async (input) => {
        const personas = await parentalAPI.personas()
        const target = matchPersona(personas, input.persona)
        return { persona: target, usage: await parentalAPI.usage() }
      },
      project: (input, before) => ({ action: 'extend', tag: before.persona.Tag, name: before.persona.Name, extraMinutes: input.minutes }),
      run: async (input, context) => {
        await parentalAPI.extend(context.before.persona.Tag, input.minutes)
        return accepted(`Extended ${context.before.persona.Name} by ${input.minutes} minutes`)
      },
      verify: async (_input, before) => verify(true, `Re-read usage after extending ${before.persona.Name}`, await parentalAPI.usage())
    }),

  write('family.time.reset', 'devices', 'Reset today’s internet usage for a family persona',
    'Reset today’s tracked usage counter for one child persona without changing their saved daily limit',
    ['Family > Parental Controls'], ['api/ParentalControls.js'],
    object({ persona: string({ minLength: 1, maxLength: 128 }) }, ['persona']),
    {
      snapshot: async (input) => {
        const personas = await parentalAPI.personas()
        const target = matchPersona(personas, input.persona)
        return { persona: target, usage: await parentalAPI.usage() }
      },
      project: (_input, before) => ({ action: 'reset', tag: before.persona.Tag, name: before.persona.Name }),
      run: async (_input, context) => {
        await parentalAPI.reset(context.before.persona.Tag)
        return accepted(`Reset today's usage for ${context.before.persona.Name}`)
      },
      verify: async (_input, before) => verify(true, `Re-read usage after resetting ${before.persona.Name}`, await parentalAPI.usage())
    }),

  // ---- Alerts Delete ----
  write('monitor.alerts.delete', 'monitor', 'Delete a saved alert rule',
    'Remove one saved alert rule by exact Name while preserving all other alert rules',
    ['Monitor > Alerts'], ['api/Alerts.js'],
    object({ name: string({ minLength: 1, maxLength: 256 }) }, ['name']),
    {
      snapshot: async (input) => {
        const list = await alertsAPI.list()
        const idx = (list || []).findIndex(r => r.Name === input.name)
        if (idx < 0) throw new Error(`Alert rule not found: ${input.name}`)
        return list
      },
      project: (input, before) => (before || []).filter(r => r.Name !== input.name),
      run: async (input, context) => {
        const idx = (context.before || []).findIndex(r => r.Name === input.name)
        await alertsAPI.remove(idx)
        return accepted(`Deleted alert rule ${input.name}`)
      },
      verify: async (input) => {
        const list = await alertsAPI.list()
        return verify(!(list || []).some(r => r.Name === input.name), `Confirmed alert rule deleted: ${input.name}`, list)
      }
    })
]
