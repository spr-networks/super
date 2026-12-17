# Secure Programmable Router (SPR) Release Notes

## v1.3.8
**Fixes**
- KVM Plugin startup did not create the bridge

## v1.3.7
**Fixes**
- API audit for correctness and fixes, primarily with device deletion, lock safety
- Fix guest device timestamps, which could broke expiries
- Update build dependencies
- Improved assistant framework 

## v1.3.6
**Fixes**
- Kernel fix for CVE-2026-139281. Bump Kernel and drop ipv6 conntrack in firewall services rules
- Note: Forwarding rules do not use ipv6, but firewall services did have ipv6 conntrack
- Update nft to drop extension headers ahead with ipv6 fragments

## v1.3.5
**Improvements**
- Display release notes in updater
**Fixes**
- Fix wireguard log spam

## v1.3.4
**Improvements**
- Relax PMF for MLO APs. This enables older devices without it to still connect
- Present dns log previews for all client buckets
- Ask SPR: a self-hosted webLLM chat assistant
**Fixes**
- Harden plugin creation
- Fix source IP filtering for port forwarding
- Filter mesh report MAC addresses for assigning new devices
- Wireguard would ignore parental blocks when the device could be on both wifi and wireguard
- Harden GuestOnly enforcement for mesh
- Web Passkeys no longer single-factor auth, and OTP codes are still needed for plugin install

## v1.3.3
**Fixes**
- When disabling MLO stale control sockets would still be queried
- Make sure all links are refreshed when credentials update

## v1.3.2
**Improvements**
- Have configs auto download when creating a backup
**Fixes**
- MT7990 performance fix for WiFi 7 link rates (see https://github.com/spr-networks/super/issues/546)
- Update base ubuntu containers for upstream apt security issue 
- Fix link queries in API for encrypted backhaul
- Fix quarantine assignment in UI

## v1.3.1
**Fixes**
- Fix roaming across encrypted backhaul

## v1.3.0
**Improvements**
- Mesh backhaul MACsec support for capable kernels
**Fixes**
- Hostap: Fix MLO VLAN handling which could leave old VIFs around, breaking connectivity 
- Support udp for transparent sinks
- Hostname overrides for .lan
- Fix UI glitch with slashes on domain search

## v1.2.20
**Improvements**
- New hostnames page
**Fixes**
- Fix UI loading for LFS
- Make DHCP names sticky
- Workaround for IPv4 UAF in linux

## 1.2.19
**Improvemens**
- Assistant experiment has a new model option
**Fixes**
- Fix support for brcmfmac with AP/VLAN
- Fix UI issues, saving supernetworks regression, other error messages

## 1.2.18
**Fixes**
- Build improvements

## v1.2.17
**Improvements**
- New experimental pi image build 
**Fixes**
- wifid: listen for events on each MLO link


## v1.2.16
**Improvements**
- New dns passthru policy
**Fixes*
- More nixos fixes
- Make sure that the web certificates regenerate upon expiry

## v1.2.15
**Fixes*
- Attempted fix for nixos upgrades with tryboot
- Fix nixos interface renaming

## v1.2.14
**Fixes*
- Setup interfaces should be cleared after setup


## v1.2.13
**Fixes**
- Fix rfkill on nixos

## v1.2.12
**Improvements*
- Harden superd unix socket (pull/533)

**Fixes**
- Fix nixos image builder
- Security updates for dependencies


## v1.2.11
**Improvements*
- New nixos build for CM5/PI5
- New TransparentSink setting for plugins

**Fixes**
- Security updates with go 1.26.10
- Update kernel
- Fix rfkill during setup

## v1.2.10
**Fix**
- Fix a regression in hostap for RSSI"

## v1.2.9
**Improvements**
- Switch to FST for domain looks up in dns-block

**Fixes**
- Yet a new kernel update

## v1.2.8
**Fixes**
- Build maintenance for raspbian, build environment

## v1.2.7
**Fixes**
- Update krun, spr-debian-kernel build versions

## v1.2.6
**Features**
- Allow superd to update the krun runtime to get security fixes
**Fixes**
- Allow plugins to download files
- Update hostap version
- Update krun kernel and dont let plugins block updates

## v1.2.5
**Fixes**
- Make container outbound whitelist more consistent with devices
- Security policy fix for plugins: Harden DHCP with the XDP filter

## v1.2.4
**Features**
- Whitelist mode for internet access
**Fixes**
- Update golang 1.26 for api
- iOS native app fixes
- krun plugins were incorrectly assigned as lan_interfaces

## v1.2.3
**Fixes**
- NetworkManager and other devices setting DF were being blocked for DHCP incorrectly

## v1.2.2
**Features**
- Make Mesh & PFW open access
**Fixes**
- Update rustap version
- pluginlist.json was missing an import
- Fix DHCP / Supernets page

## v1.2.1
**Fixes**
- Support more rustap configurations
- Harden file writes
- Update hostap version
- Add a CSP of default-src self for sandboxed iframes
- Fix dhcp interface regex for plugins

## v1.2.0
**Features**
- krun/KVM support for plugins
- Plugin UI is sandboxed by default now
- New feature flags
- Reintroduce Webauthn support
- Add iOS biometrics support
- Refactor api's docker access
- Support for rustAP beta as an alternative to hostapd (feature flag)
- Self-hosted WebLLM Assistant (feature flag)
**Fixes**
- Fixed device.json file writes and locking

## v1.1.14
**Fixes**
- Fix route spam 
- CustomDNS element nft rules were broken
- Wireguard multicast was broken

## v1.1.13
**Features**
- ASN/Geoblock support
- Consolidate traffic views and add traffic insights
- Add improved internet health, failover screen
**Fixes**
- Improve dhcp reliability when setting up a wifi uplink
- Clarify the role of wifi passwords during the setup wizard
- Harden image pull when vetting digests
- Fix fd close error handling for link ping

## v1.1.12
**Features**
- Topology sink support
- Show build attestation in Plugins listing
- Improved alerts
- New theme & custom font support
**Fixes**
- Make software update flow easier to understand
- Call compose down when a plugin is deleted, and fall thru on update failures

## v1.1.11
**Fixes**
- Re-release for merge failure

## v1.1.10
**Fixes**
- Fix plugin startup races
- Fix wireguard bug

## v1.1.9
**Features**
- Topology on react native, for iOS & android
- Allow plugins to extend topology
**Fixes**
- Fix plugins UI glitches
- Hostapd security update

## v1.1.8
**Features**
- Add topology map and mesh/API support for it
- Add device classification flows
- Add more filters for bulk editing
- Parental controls for time limits
**Fixes**
- Improve mesh refresh for api restarts
- Fix UI glitch with guest networks showing as enabled when not set
- Cache attestation results

## v1.1.7
**Features**
- Add new ui themes
- base/scripts now includes a tool to verify reproducible container builds against sigstore
- Add devices to a new service endpoint from within the UI
**Fixes**
- Fix endpoint fw rules, further nft cleanup and bug fixes
- Update node dependencies & CI

## v1.1.6
**Features**
- Begin showing attestation info in the System info pane
**Fixes**
- Update hostapd
- Add missing add device button removed during bulk edits
- Fix more FS timestamp fixes for bit-reproducible docker builds

## v1.1.5
**Fixes**
- FS timestamp fixes for bit-reproducible docker builds

## v1.1.4
**Fixes**
- iOS UI glitches
- Improved wireguard disable from plugins toggle
- Deleting a device now deletes its dns history bucket
**Improvements**
- Enable bit-reproducible docker builds
- Plugin restart button

## v1.1.3
**Fixes**
- Build improvements for attestation, node updates
- Improve firewall settings UI forms, add descriptions
- Fix removal of expired roles in coredns-block
- Fix 40MHz channel selection bugs
- Fix DNS settings checkboxes

## v1.1.2
**Fixes**
- api.github aggressively limits public attestation checks so switch to ghcr registry

## v1.1.1
**Fixes**
- Fix db/bus buffering 
- Fix iOS select menu for dns log filter 
**Improvements**
- New UI for bulk device edits


## v1.1.0 
**Fixes**
- address hostapd use-after-free bug with mld
**Improvements**
- Enforce build attestation for updates
- Remove gRPC dependency for sprbus, migrating to sprbus-json
- Switch to direct nftables calls to reduce overhead 

## v1.0.35
**Fixes**
- Add MLO failed neighbor scan patch

## v1.0.34
**Fixes**
- Fix guest network handling with mesh
**Note**
- Disable ubuntu installer in favor of raspbian as main supported OS.

## v1.0.33
**Fixes**
- Fix display for 802.11be in wireless clients page
- Relax installer restrictions with API access from wired ports
- Update 6.18 kernel for security fixes

## v1.0.32
**Features**
- Add an authorized SSH key for the ubuntu user from the web UI (will not overwrite an existing `authorized_keys`)
- Time sync: System Info shows router/browser drift with a Sync Now button; OTP setup warns when the clock is off
- Enable `systemd-timesyncd` on raspbian, ubuntu and clearfog images
- Update CoreDNS
- Refresh mt7996 firmware in the installer
**Fixes**
- Workaround for uplink interface being down on boot (#471)
- Devices: Add Device button now floats on web while scrolling, matching mobile
- Wifi settings: checkbox rows wrap on narrow screens so all options are reachable on mobile
- System Info: fix duplicate-key warning in Configs backup list and stop a runtime crash when `/time` is unavailable

## v1.0.31
**Fixes**
- Detect when uplink/downlink are misconfigured on a fresh install and prompt to fix
- Update to 26.04 for ubuntu and use new spr-debian kernel with security fixes

## v1.0.30
**Features**
- Add iperf3, tcpdump to host images
- Add deauth to wireless devices menu 
**Fixes**
- Fix container cache
- Fix setup defaults for MLO

## v1.0.29
**Fixes**
- Improved MLO support
- More installer fixes for raspbian 

## v1.0.28
**Fixes**
- Installer fixes for raspbian
- Add missing board-2.bin for ubuntu ath12k

## v1.0.27
**Base Image Features**
- Configure better PQ support for sshd 
- Updated debian install configuration, interface naming
- Rebuilt raspbian kernel with kernel hardening enabled
- Add experimental AP/VLAN support for brcmfmac
**SPR Features*
- Shrunk CoreDNS build by disabling extras
- Added support to hostapd for dynamic vlan assignment on fullmac 

## v1.0.26
**Features**
- Introduce Raspbian Image with ath12k support for WiFi-7
- MLO Support 
- Allow editing site vpns without having to remove them first
**Fixes**
- Update golang dependencies

## v1.0.25
**Fixes**
 * [api] Fix vlan trunk refresh deadlock   
 * [multicast_udp_proxy] [mesh] in the mesh backhual case we do want to send back out over the same interface
 * Upgrade Ubuntu ISO base image

## v1.0.24
**Fixes**
Fix interface naming race condition for cm5 devices 
Update to 24.04.4 LTS 

## v1.0.23
**Improvements**
- Link view now supports additional IP/routes
- New experimental installer terminal UI

**Fixes**
- fix ipv4 parsing exception for link views with ipv6
- do not enable bss randomization by default
- auto assign addresses to floating hardware macs
- pick a subnet better
- fix the wifi renaming script as it was buggy
- add more sanitization since the interface names can have shell metacharacters (yay linux)

## v1.0.19-22
**Improvements**
- Fix mesh deadlocks
- Enable neighbor reports by default
- Installer fixes

## v1.0.18

**Improvements*
Switch to LTS 24.04.3 for base image


## v1.0.17
**Fixes**
- Fix builds for multi node, self-hosted

## v1.0.16
**Improvements**
- Added RSSI threshold support for limiting when devices connect
- Added support for multiple TLS dns upstreams to coredns
- Support open ssid for uplink connections
**Fixes**
- Smoothed out OTP flow for plugins, fixed OTP login, added OTP rate limits
- Golang module updates

## v1.0.15
**Fixes**
- Bump build for guest ap fix
- Add gvisor demo
- Add watchdog support
- Fix OTP bug with API, breaking login with otp

## v1.0.14
**Fixes**
- Fix viewport size for plugins
- Fix pending devices vs guest ap

## v1.0.13
**Improvements**
- Show QR Code for Guest WiFi
- New "guestonly" policy for Guest APs

## v1.0.12
**Improvements**
- Golang version update & module upgrades
- New API Block Policy to restart API/SSH access
- Support for Guest SSIDs with static passwords
**Fixes**
- When multiple uplinks are configured but disconnected, choose only uplinks with routes set

## v1.0.11
**Improvements**
- Tabbed Firewall Views
- New PFW Flow Search
- Client Select Redesign with Search
**Fixes**
- Fix dhcp time updates when editing devices and IP is not changed

## v1.0.10
**Improvements**
- 24.10 installer for CM5 support
**Notes**
- 25.04 has driver compatibility problems with r8125, mt7915e pending

## v1.0.9
**Fixes**
- When resetting a wireless interface a bug was introduced with CCMP-128 set incorrectly

## v1.0.8
**Improvements**
- Support for CM5 board & installer
- Improved LANIF support
- Throw events apport crashes
**Fixes**
- Fix interface name swapping races with mt7915e, other DBDC cards
- When setting an uplink MAC address it was incorrectly removed from the uplink set
- Disabled GCMP by default since it broke some HiSuite devices


## v1.0.5
**Improvements**
- Override DNS for devices
- Outbound firewall rules
- Users can now override System Outbound DNS with DNAT

## v1.0.4
**Improvements**
- New Icons
- New Blocklist View
- Support for Override Lists
- Can now use blocklists to categorize domains
- Can now update wifi passwords on the edit device view
- New Icons
**Fixes**
- Fix operating class for 5ghz channel selection

## v1.0.3
**Fixes**
- Support for DNS Configuration Updates incorrectly cleared plugin settings
- Fix Virtual nft rules bug

## v1.0.2
**Improvements**
- Introduces CNAME Support for DNS Overrides
**Fixes**
- dns:family policy fix in UI

## v1.0.1
**Improvements**
- Emoji support for ssids in wifi uplink, dashboard
- Policy based DNS Selection for devices, for Family Friendly DNS
- DNS Blocklists can now categorize logs and optionally block
**Fixes**
- Hardens conntrack #375. This prevents 1 hop attacak against conntrack for IP spoofing on externally exposed service ports
- #375 also prevents UDP spoofing across VLANs by moving the MAC filter before conntrack
- Packet_logs sometimes dropped messages with unsupported payload types

## v1.0
**Improvements**
- CI has Attestation with cosign, gh attest now for containers & isos
- Improved Link Settings UI with icons
- DB API now supports strict min/max and ordering asc/dsc

**Fixes**
- Fix default service port flush for lan interfaces
- Fix DB Locking

## v0.3.25
**Improvements**
- In the base container, removed xattr for ping, to increase kernel compatibility

## v0.3.24
**Improvements**
- Service healthcheck 
- Events view with multiple event types
- Timeline view for events
- WiFi AP Widget now shows frequency
**Fixes**
- OTP Code required for backups, feature setting

## v0.3.23
**Fixes**
- Various fixes for Setup
- Show up to date subnet info when restoring from backup
- Devices list will now only show authorized as green, and associated only as Yellow
- Have mesh sync back off while work is runing
**Improvements**
- Show time in current browser's timezone
- Add docker service status API
- Add health check to home page
- Keep SSID on wifi config reset 

## v0.3.22 
- Fix for device expiries

## v0.3.21
- Switch to 24.04.1 base image


## v0.3.20
**Changes**
- PLUS users now use plus.supernetworks.org for git and registry
**Fixes**
- WiFi selection bug with 149,165 on 80mhz has been fixed
- Setup improvements, enable HTTP setup again
- Embed docker gpg key in superd to fix github CI flakiness
**Improvements**
- Add IP addresses to auth events
- Change setup ap name


## v0.3.19
**Fixes**
* Better setup 
* Better Mesh UI

## v0.3.18
Improvements
* TLS support for mesh setup
* Improved setup flow UI
* Reduce logging on HTTP services
* H2E support in wifid

## v0.3.17
**Fixes**
* After applying BSSID randomization, always restart wifid 

## v0.3.16
**Fixes**
* Security fix for OTP bypass on plugin update
* Clean up Plugin URI route
* Fix PFW Abort
* Clean up OTP handling

## v0.3.15
**Fixes**
* Address APNS memory consumption bug 
* Ping API call was broken 
* Undo shadowports mitigation as it breaks sitevpn use cases

Improvements
* API performance refactoring with the event bus & notifications channel
* Improved packet_logs performance with cached interface name lookups

## v0.3.14
**Fixes**
* Fix deadlock in API with Devices mutex
* Fix setup transitions, rework setup flow

Improvements
* Add wireguard hardening for shadow port attacks
* Add static public routes for plugins
* Support SPR WiFI6e hats by default in spr build images
* Support submodules for plugin code

## v0.3.13
Improvements
* New BSSID Randomization Feature
* New Setup flow for SPR
* New PI installer with qemu aarch64
* Improved TLS Support
* Reworked UI for more tabbed views where logical

## v0.3.12
Key Fixes
* Fix multicast proxy skipping AP interfaces incorrectly
Improvements
* LAN Link under one view
* Device List UI improvements
* ACS support
* If something goes wrong with WiFi config/channels, load a failsafe
* Hostapd updated from upstream

## v0.3.11
Major change
* Image builder set to 24.04 base.
Key Fixes
* Plugin events from superd introduced a problem with older versions of docker, causing restart issues. now fixed in dev branch
* Fixed incorrect UI redirect when no devices with a MAC address were left
Improvements
* New Device view, faster, with sorting by IP, Time, Name, Tag & Group
* Rendered Devices are now clickable throughout the UI
* WiFi Channel selection fixed. It would hang on the wrong band when switching interfaces
* Moved version check into badge on top instead of popups
* Alerts view now categorizes by alert type and are searchable
* Simple field counts for the Alerts & Events views
* Container networking is now under a Containers Tab under System Info
* Arp under System Info -> Network Info Tab
* Supernetworks view is now "DHCP Settings"

## v0.3.10
* Revert wpa2 behavior for wpa3 devices for now

## v0.3.9
* Various bug fixes
* Stop applying wpa2 to wpa3 devices

## v0.3.8
* Improve e2e testing
* Add fixes for 'disabled' policy handling
* Fix policy handling for multiple container interface rules
* Alerting improvements

## v0.3.7
* Rename builtin groups as Policies, to clarify Group vs Tag vs Policy
* Merged dns rebinding and block plugin, added UI to turn off rebinding protection
* Changed cache behavior to no longer cache NXDomain, so permit override is instant
* Added iOS Push Notification Support
* Can now name router from UI
* Can now override MAC addresses for interfaces
* Fixed Scoped Token Paths to allow :r path to come first

## v0.3.6
* Fix regression with VPN only mode devices

## v0.3.5
* Alert view fixes & UI Fixes
* Catch auth:failure events by default
* Add device names as '.lan' domains
* Update base image to 23.10 mantic for pi5 support with the 6.5 kernel

## v0.3.4
* Support for 6-e channel calculation in API
* Add decorators to alert templates
* Fast Plugin install with URL & OTP
* For Pis, enable a Setup AP for easy access
Key Fixes
* Multitude of UI/Gluestack fixes (see github issue tracker)

## v0.3.3
* New Alerts functionality
* New Events filters, Events UI Improvements
* Migrate notifications to new Alerts view
* Add OTP hardening for tokens, OTP support
* Add Easy Plugin install with OTP Check
* Add TLS during install, TLS on in UI
* Add Report Install/Auto Check for Updates flags
Key Fixes
* Fix Mesh UI Display error
* Fix UI Tag, Group selection
* Fixed DB Compaction logic to store more events, increased fill limit
* Fix SrcPort

## v0.3.2
* Fixes for DNS Log date picker
* Add Domain info from recent lookups to TrafficList and the packet event log
* Add tag support and populating interfaces from Docker for Custom Interface rules
* Further simplify some dialogues in simple mode
* Fix reload of custom compose paths, without restarting superd
* Reduce UI load size by switching syntax highlighter for events

## v0.3.1

* Add 'api' group for Custom Interface firewall rules, to enable SPR API Access
* Custom Interface Rules now offer an optional route destination
* New DNS View filters and search
* Improved support for SPR Virtual mode and PLUS
* Reduce DNS-Block memory consumption with BoltDB
* Refactor www:auth events into auth:failure/ auth:success events
* Scrubbed PSKs from device events from API
* Keyboard shortcut for search on desktop: shift+/

## v0.3

* New API `/firewall/custom_interface` for joining new interfaces to the network, as if they were devices. Supports assigning device groups such as `wan`, `lan`, `dns` and custom groups.
* New container networks view for an overview of the docker containers on custom (non-default) networks.
* Firewall view has new `Custom Interface Access` rules for updating `custom_interface` rules
* Introduce "Simple" view for UI to reduce cognitive overload for new users
* Wireguard clients can now access LAN services again
* Add `base/configs/custom_compose_paths.json` support to superd, enabling loading of custom compose files from the UI
* Pretty Events in Event Log

**Fixes**
* UI errors related to the gluestack migration (wifi uplink, PFW, misc)
* Fix tag and group list normalization to remove empty entries
* VPN Endpoint/Domain name add was broken
